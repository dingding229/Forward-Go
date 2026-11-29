import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18658';
const shots = join(tmp, 't26-screens');
const dataDir = join(tmp, 't26-data');
const container = 'forward-go-t26-ui';
const delay = ms => new Promise(r => setTimeout(r, ms));

async function until(fn, label, timeout = 30000) {
  const end = Date.now() + timeout;
  do {
    try { const v = await fn(); if (v) return v; } catch {}
    await delay(300);
  } while (Date.now() < end);
  throw new Error(`超时: ${label}`);
}

async function req(path, init = {}) {
  const r = await fetch(host + path, { ...init, signal: AbortSignal.timeout(4000) });
  if (!r.ok) throw new Error(`${path} HTTP ${r.status}`);
  return r.json();
}

spawnSync('docker', ['rm', '-f', container]);
spawnSync('sudo', ['rm', '-rf', dataDir]);
mkdirSync(dataDir, { recursive: true });
assert.equal(spawnSync('docker', [
  'run', '--detach', '--name', container, '--network', 'host', '--memory', '1g', '--cpus', '2',
  '-e', 'LISTEN=127.0.0.1:18658', '-e', `PANEL_URL=${host}`, '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t26:base',
], { stdio: 'inherit' }).status, 0);

try {
  await until(async () => (await req('/api/auth/status')).initialized === false, '面板启动');
  const log = spawnSync('docker', ['logs', '--tail', '30', container], { encoding: 'utf8' });
  const setup = (log.stdout + log.stderr).match(/首次注册密钥:\s*([a-f0-9]{32})/)?.[1];
  assert.ok(setup, '未取得首次注册密钥');
  console.log(`::add-mask::${setup}`);
  const auth = await req('/api/auth/register', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ setup_key: setup, username: 'acceptance', password: randomBytes(24).toString('hex') }),
  });
  console.log(`::add-mask::${auth.token}`);
  const headers = { Authorization: `Bearer ${auth.token}`, 'Content-Type': 'application/json' };

  const node = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'Tencent 广州', remark: '手动更新恢复实测' }) });

  // Inject a stale failed upgrade record into SQLite (simulating timed-out one-click upgrade)
  const pySql = `import glob, sqlite3, time
dbs = glob.glob('${dataDir}/*.db') + glob.glob('${dataDir}/*.sqlite')
c = sqlite3.connect(dbs[0])
c.execute("INSERT OR REPLACE INTO upgrades(node_id,state,msg,target,updated_at) VALUES(?,?,?,?,?)", (${node.id}, 'failed', '升级超时', '2.4.1', int(time.time())-300))
c.commit()`;
  assert.equal(spawnSync('sudo', ['python3', '-c', pySql], { encoding: 'utf8' }).status, 0);

  const before = (await req('/api/nodes', { headers })).find(n => n.id === node.id);
  assert.equal(before.upgrade.state, 'failed', '初始应为 failed');

  // Reconnect real latest 2.4.1 fwd-agent (simulating manual reinstall)
  const d1 = join(tmp, 'agent-241-data'); mkdirSync(d1, { recursive: true });
  spawn('sudo', ['-E', join(tmp, 't26-core/fwd-agent-241')], {
    env: { ...process.env, PANEL_URL: host, NODE_TOKEN: node.token, CORE_BIN: join(tmp, 't26-core/fwd-core-241'), DATA_DIR: d1 },
    stdio: 'ignore',
  });

  const after = await until(async () => {
    const x = (await req('/api/nodes', { headers })).find(n => n.id === node.id);
    return x && x.online && x.agent_version === '2.4.1' && x.upgrade.state === 'done' ? x : null;
  }, '最新被控上线后应清除 failed 状态为 done');

  const b = await chromium.launch({ headless: true });
  try {
    const page = await b.newPage({ viewport: { width: 1280, height: 900 } });
    await page.addInitScript(({ token, expires_at }) => {
      localStorage.setItem('fg_panel_token', token);
      localStorage.setItem('fg_panel_expires', String(expires_at));
    }, auth);
    await page.goto(host + '/nodes');
    await page.getByText('Tencent 广州').first().waitFor({ timeout: 15000 });
    await page.getByText('最新', { exact: true }).first().waitFor({ timeout: 10000 });
    await delay(300);
    const bodyText = await page.evaluate(() => document.body.innerText);
    assert.equal(bodyText.includes('更新失败'), false, '不应再显示「更新失败」');
    assert.equal(bodyText.includes('重试'), false, '不应再显示「重试」');
    await page.screenshot({ path: join(shots, 'nodes-cleared-1280.png') });
  } finally {
    await b.close();
  }

  const summary = {
    before_state: before.upgrade.state,
    after_state: after.upgrade.state,
    after_msg: after.upgrade.msg,
    agent_version: after.agent_version,
    upgrade_available: after.upgrade_available,
  };
  await writeFile(join(shots, 't26-result.json'), JSON.stringify(summary, null, 2));
  console.log(JSON.stringify(summary));
} finally {
  spawnSync('sudo', ['pkill', '-f', 'fwd-agent']);
  spawnSync('docker', ['rm', '-f', container]);
  spawnSync('sudo', ['rm', '-rf', dataDir]);
}
