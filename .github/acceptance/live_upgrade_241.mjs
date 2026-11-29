import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18638';
const shots = join(tmp, 't24b-screens');
const dataDir = join(tmp, 't24b-live-data');
const container = 'fg-live-240';
const delay = ms => new Promise(r => setTimeout(r, ms));

async function until(fn, label, timeout = 120000) {
  const end = Date.now() + timeout;
  do {
    try { const v = await fn(); if (v) return v; } catch {}
    await delay(300);
  } while (Date.now() < end);
  throw new Error(`超时: ${label}`);
}

async function req(path, init = {}) {
  const r = await fetch(host + path, { ...init, signal: AbortSignal.timeout(5000) });
  if (!r.ok) throw new Error(`${path} HTTP ${r.status}`);
  return r.json();
}

spawnSync('docker', ['rm', '-f', container]);
spawnSync('sudo', ['rm', '-rf', dataDir]);
mkdirSync(dataDir, { recursive: true });
assert.equal(spawnSync('docker', ['pull', 'dingding229/forward-go:2.4.0'], { stdio: 'inherit' }).status, 0);
assert.equal(spawnSync('docker', [
  'run', '--detach', '--name', container, '--network', 'host', '--memory', '1g', '--cpus', '2',
  '-e', 'LISTEN=127.0.0.1:18638', '-e', `PANEL_URL=${host}`, '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'dingding229/forward-go:2.4.0',
], { stdio: 'inherit' }).status, 0);

try {
  await until(async () => (await req('/api/auth/status')).initialized === false, '2.4.0 正式镜像启动', 30000);
  const log = spawnSync('docker', ['logs', '--tail', '30', container], { encoding: 'utf8' });
  const setup = (log.stdout + log.stderr).match(/首次注册密钥:\s*([a-f0-9]{32})/)?.[1];
  assert.ok(setup, '未取得首次注册密钥');
  console.log(`::add-mask::${setup}`);
  const auth = await req('/api/auth/register', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ setup_key: setup, username: 'live241', password: randomBytes(24).toString('hex') }),
  });
  assert.ok(auth.token);
  console.log(`::add-mask::${auth.token}`);
  const headers = { Authorization: `Bearer ${auth.token}` };
  assert.equal((await req('/api/system/info', { headers })).version, '2.4.0');

  const b = await chromium.launch({ headless: true });
  try {
    const page = await b.newPage({ viewport: { width: 1440, height: 1050 } });
    await page.addInitScript(({ token, expires_at }) => {
      localStorage.setItem('fg_panel_token', token);
      localStorage.setItem('fg_panel_expires', String(expires_at));
    }, auth);
    const card = page.getByTestId('system-update-settings');
    await page.goto(host + '/settings');
    await card.getByRole('button', { name: '检查更新', exact: true }).click();
    await card.getByText('可升级', { exact: true }).waitFor({ timeout: 20000 });
    await card.getByText('2.4.1', { exact: true }).first().waitFor({ timeout: 5000 });
    await page.screenshot({ path: join(shots, '01-before-upgrade-1440.png') });

    const navDone = Promise.all([
      page.waitForEvent('framenavigated', { predicate: f => f === page.mainFrame(), timeout: 130000 }),
      page.getByText('面板已升级至 2.4.1，即将刷新页面', { exact: true }).waitFor({ state: 'visible', timeout: 120000 }),
    ]);
    await card.getByRole('button', { name: '立即升级', exact: true }).click();
    await page.getByRole('dialog').getByRole('button', { name: '立即升级', exact: true }).click();

    await navDone;
    const reloaded = await page.waitForFunction(
      () => performance.getEntriesByType('navigation')[0]?.type === 'reload',
      undefined, { timeout: 15000 },
    ).then(() => true);
    assert.ok(reloaded, '页面未自动 reload');
    await card.getByText('2.4.1', { exact: true }).first().waitFor({ timeout: 15000 });
    await delay(400);
    await page.screenshot({ path: join(shots, '02-after-reload-1440.png') });

    // Check API & backup
    const info1 = await req('/api/system/info', { headers });
    const upd1 = await req('/api/system/update', { headers });
    assert.equal(info1.version, '2.4.1');
    assert.equal(upd1.current, '2.4.1');
    assert.equal(upd1.running_from, 'data');
    const bkp = spawnSync('sudo', ['find', join(dataDir, 'backups'), '-name', 'forward-go-pre-upgrade-2.4.1-*.sqlite', '-size', '+0c', '-type', 'f', '-print'], { encoding: 'utf8' });
    assert.ok(bkp.status === 0 && bkp.stdout.trim(), '缺少升级前数据库备份');

    // Restart container and verify 2.4.1 persists from data dir
    assert.equal(spawnSync('docker', ['restart', container], { stdio: 'inherit' }).status, 0);
    await until(async () => (await req('/api/system/info', { headers })).version === '2.4.1', '重启容器后保持 2.4.1', 30000);
    const upd2 = await req('/api/system/update', { headers });
    assert.equal(upd2.current, '2.4.1');
    assert.equal(upd2.running_from, 'data');

    // Check 1280 nodes page on upgraded 2.4.1
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(host + '/nodes');
    await delay(500);
    await page.screenshot({ path: join(shots, '03-after-restart-nodes-1280.png') });

    const summary = {
      upgraded_version: info1.version,
      running_from_after_upgrade: upd1.running_from,
      backup_file: bkp.stdout.trim().split('\n')[0].split('/').pop(),
      reloaded_automatically: reloaded,
      persisted_after_restart: { version: upd2.current, running_from: upd2.running_from },
    };
    await writeFile(join(shots, 'live-upgrade-241.json'), JSON.stringify(summary, null, 2));
    console.log(JSON.stringify(summary));
  } finally {
    await b.close();
  }
} finally {
  spawnSync('docker', ['rm', '-f', container]);
  spawnSync('sudo', ['rm', '-rf', dataDir]);
}
