import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18618';
const shots = join(tmp, 't23-screens');
const mode = process.argv[2];
assert.ok(['fast', 'normal'].includes(mode));
const shot = name => join(shots, `${mode}-${name}-1440.png`);
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
async function until(f, label, timeout = 30000) {
  const end = Date.now() + timeout;
  do {
    try { const answer = await f(); if (answer) return answer; } catch {}
    await delay(250);
  } while (Date.now() < end);
  throw new Error(label);
}
async function request(path, init = {}) {
  const r = await fetch(host + path, { ...init, signal: AbortSignal.timeout(2000) });
  if (!r.ok) throw new Error(`${path} HTTP ${r.status}`);
  return r.json();
}
await until(async () => (await request('/api/auth/status')).initialized === false, '验收基线无法启动');
const log = spawnSync('docker', ['logs', '--tail', '30', 'forward-go-t23b-base'], {encoding: 'utf8'});
const setup = (log.stdout + log.stderr).match(/首次注册密钥:\s*([a-f0-9]{32})/)?.[1];
assert.ok(setup, '没有取得一次性测试注册密钥');
console.log(`::add-mask::${setup}`);
const auth = await request('/api/auth/register', {
  method: 'POST', headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ setup_key: setup, username: 'acceptance', password: randomBytes(24).toString('hex') }),
});
assert.ok(auth.token, '验收账号注册失败');
console.log(`::add-mask::${auth.token}`);
const headers = { Authorization: `Bearer ${auth.token}` };
const status = () => request('/api/system/update', { headers });
const upgraded = async () => (await request('/api/system/info', {headers})).version === '2.4.1';
const b = await chromium.launch({ headless: true });
try {
  const page = await b.newPage({ viewport: {width: 1440, height: 1100} });
  await page.addInitScript(({ token, expires_at }) => {
    localStorage.setItem('fg_panel_token', token);
    localStorage.setItem('fg_panel_expires', String(expires_at));
  }, auth);
  const card = page.getByTestId('system-update-settings');
  await page.goto(host + '/settings');
  await card.getByRole('button', { name: '检查更新', exact: true }).click();
  await card.getByText('可升级', { exact: true }).waitFor();
  await page.screenshot({path: shot('01-before')});
  let acceptStarted = false;
  let activeWasReturned = false;
  const samples = [];
  await page.route('**/api/system/update', async route => {
    if (!acceptStarted || route.request().method() !== 'GET') return route.continue();
    // Exercise a real, allowed ordering: the next poll reaches the server
    // after its short restarting state. No endpoint response is fabricated.
    if (mode === 'fast' && activeWasReturned) await until(upgraded, '指定新版未启动', 110000);
    const r = await route.fetch({ timeout: 30000 });
    const v = await r.json();
    samples.push({ current: v.current, state: v.state });
    if (v.current === '2.4.0' && v.state === 'downloading') activeWasReturned = true;
    return route.fulfill({response: r});
  });
  await card.getByRole('button', {name: '立即升级', exact: true}).click();
  const confirm = page.getByRole('dialog').getByRole('button', {name: '立即升级', exact: true});
  const complete = Promise.all([
    page.waitForEvent('framenavigated', { predicate: frame => frame === page.mainFrame(), timeout: 125000 }),
    page.getByText('面板已升级至 2.4.1，即将刷新页面', { exact: true })
      .waitFor({ state: 'visible', timeout: 120000 })
      .then(() => page.screenshot({path: shot('03-success-message'), animations: 'disabled', timeout: 800})),
  ]).then(() => null, error => error);
  acceptStarted = true;
  await confirm.click();
  await card.getByText(/下载更新中|正在校验官方签名/).first().waitFor();
  await page.screenshot({path: shot('02-upgrading')});
  await until(upgraded, '后端未成功启动新版', 120000);
  const after = await status();
  assert.equal(after.running_from, 'data');
  const manifest = JSON.parse(await readFile(join(tmp, 't23-bundles/v2.4.1/forward-go-release.json'), 'utf8'));
  const dist = await fetch(host + '/agent/checksums.txt');
  assert.equal(dist.status, 200);
  const newChecksums = await dist.text();
  assert.ok(newChecksums.includes('# version=2.4.1'));
  assert.equal(createHash('sha256').update(newChecksums).digest('hex'), manifest.assets.amd64.files['agent/checksums.txt'].sha256);
  const files = spawnSync('sudo', ['find', join(tmp, 't23-data/backups'), '-name', 'forward-go-pre-upgrade-2.4.1-*.sqlite', '-size', '+0c', '-type', 'f', '-print'], {encoding: 'utf8'});
  assert.ok(files.status === 0 && files.stdout.trim(), '缺少升级前数据库快照');
  const browserError = await complete;
  const reloaded = browserError ? false : Boolean(await page.waitForFunction(
    () => performance.getEntriesByType('navigation')[0]?.type === 'reload',
    undefined, { timeout: 12000 },
  ).then(handle => handle.dispose().then(() => true), () => false));
  const result = { mode, version: after.current, running_from: after.running_from, backup: true, new_distribution: true, samples, automatic_reload: reloaded, browser_error: browserError?.message };
  await writeFile(join(shots, `${mode}-result.json`), JSON.stringify(result, null, 2));
  console.log(JSON.stringify(result));
  assert.ifError(browserError);
  assert.ok(reloaded, '新版已启动，但页面未自动刷新');
  const from = samples.findIndex(s => s.current === '2.4.0' && s.state === 'downloading');
  assert.ok(from >= 0, '没有收到真实的 downloading 状态');
  if (mode === 'fast') assert.deepEqual(samples[from + 1], {current: '2.4.1', state: 'idle'});
  else assert.ok(samples.slice(from + 1).some(s => s.current === '2.4.0' && s.state === 'restarting'), '未观察到 restarting');
  await card.getByText('2.4.1', {exact: true}).first().waitFor();
  await page.screenshot({path: shot('04-reloaded')});
} finally {
  await b.close();
}
