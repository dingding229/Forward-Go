import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18618';
const shots = join(tmp, 't23-screens');
const dataDir = join(tmp, 't23-data-ui');
const container = 'forward-go-t23c-ui';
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
const startRes = spawnSync('docker', [
  'run', '--detach', '--name', container, '--network', 'host', '--memory', '1g', '--cpus', '2',
  '-e', 'LISTEN=:18618', '-e', 'PANEL_URL=http://localhost:18618', '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t23c:base',
], { encoding: 'utf8' });
assert.equal(startRes.status, 0, startRes.stderr);

const procs = [];
try {
  await until(async () => (await req('/api/auth/status')).initialized === false, 'UI 验收面板启动');
  const log = spawnSync('docker', ['logs', '--tail', '30', container], { encoding: 'utf8' });
  const setup = (log.stdout + log.stderr).match(/首次注册密钥:\s*([a-f0-9]{32})/)?.[1];
  assert.ok(setup, '未取得首次注册密钥');
  console.log(`::add-mask::${setup}`);
  const auth = await req('/api/auth/register', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ setup_key: setup, username: 'acceptance', password: randomBytes(24).toString('hex') }),
  });
  assert.ok(auth.token);
  console.log(`::add-mask::${auth.token}`);
  const headers = { Authorization: `Bearer ${auth.token}`, 'Content-Type': 'application/json' };

  const n1 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'Neburst 日本', remark: '双栈实测' }) });
  const n2 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'PortChannel Zero 香港', remark: 'v2.3.3 兼容' }) });
  const n3 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'BandwagonHost 洛杉矶', remark: '公网双栈展示' }) });

  // Start real v2.4.0 dual-stack agent first (localhost resolves 127.0.0.1 + ::1)
  const d1 = join(tmp, 'agent-240-data'); mkdirSync(d1, { recursive: true });
  const a1 = spawn('sudo', ['-E', join(tmp, 't23-core/fwd-agent-240')], {
    env: { ...process.env, PANEL_URL: 'http://localhost:18618', NODE_TOKEN: n1.token, CORE_BIN: join(tmp, 't23-core/fwd-core-240'), DATA_DIR: d1 },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let a1Err = '';
  a1.stderr.on('data', d => { a1Err += d.toString(); });
  procs.push(a1);

  let lastNodes = [];
  const dualNode = await until(async () => {
    lastNodes = await req('/api/nodes', { headers });
    const x = lastNodes.find(n => n.id === n1.id);
    return x && x.online && x.ipv4 && x.ipv6 ? x : null;
  }, 'v2.4.0 双栈被控上线并上报 IPv4+IPv6', 30000).catch(e => {
    console.error('nodes snapshot:', JSON.stringify(lastNodes));
    console.error('a1 stderr:', a1Err.slice(-800));
    throw e;
  });

  // Start real legacy v2.3.3 agent after a1 finishes nftables init
  const d2 = join(tmp, 'agent-233-data'); mkdirSync(d2, { recursive: true });
  const a2 = spawn('sudo', ['-E', join(tmp, 't23-core/v233/fwd-agent-linux-amd64')], {
    env: { ...process.env, PANEL_URL: 'http://127.0.0.1:18618', NODE_TOKEN: n2.token, CORE_BIN: join(tmp, 't23-core/fwd-core-240'), DATA_DIR: d2 },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let a2Err = '';
  a2.stderr.on('data', d => { a2Err += d.toString(); });
  procs.push(a2);

  const legacyNode = await until(async () => {
    lastNodes = await req('/api/nodes', { headers });
    const x = lastNodes.find(n => n.id === n2.id);
    return x && x.online && (x.ipv4 || x.ip) ? x : null;
  }, 'v2.3.3 旧版被控兼容上线', 30000).catch(e => {
    console.error('nodes snapshot:', JSON.stringify(lastNodes));
    console.error('a2 stderr:', a2Err.slice(-800));
    throw e;
  });

  // Set realistic public dual-stack IP on n3 so hover popover renders real region + ASN
  const pySql = `import glob, sqlite3, time
dbs = glob.glob('${dataDir}/*.db') + glob.glob('${dataDir}/*.sqlite')
assert dbs, 'no sqlite db in ${dataDir}'
c = sqlite3.connect(dbs[0])
c.execute("UPDATE nodes SET ip='1.1.1.1', ipv4='1.1.1.1', ipv6='2606:4700:4700::1111', last_seen=? WHERE id=?", (int(time.time())-9, ${n3.id}))
c.commit()`;
  const sqlRes = spawnSync('sudo', ['python3', '-c', pySql], { encoding: 'utf8' });
  assert.equal(sqlRes.status, 0, sqlRes.stderr);

  // Create realistic forwarding rules
  await req('/api/rules', { method: 'POST', headers, body: JSON.stringify({ node_id: n1.id, name: '日本媒体中转专线', listen_port: 21001, remote: '1.1.1.1:443', protocol: 'tcp+udp', enabled: true }) });
  await req('/api/rules', { method: 'POST', headers, body: JSON.stringify({ node_id: n2.id, name: '香港低延迟游戏转发', listen_port: 21002, remote: '8.8.8.8:443', protocol: 'tcp', enabled: true }) });
  await req('/api/rules', { method: 'POST', headers, body: JSON.stringify({ node_id: n3.id, name: '洛杉矶备用中继线路', listen_port: 21003, remote: '9.9.9.9:443', protocol: 'tcp', enabled: true }) });

  const b = await chromium.launch({ headless: true });
  const report = {
    dual_stack_agent: { id: dualNode.id, ipv4: dualNode.ipv4, ipv6: dualNode.ipv6, version: dualNode.agent_version },
    legacy_v233_agent: { id: legacyNode.id, ip: legacyNode.ip, ipv4: legacyNode.ipv4, version: legacyNode.agent_version },
    layouts: {},
  };
  try {
    for (const width of [1280, 1440, 1920, 375]) {
      const page = await b.newPage({ viewport: { width, height: width === 375 ? 812 : 1000 } });
      await page.addInitScript(({ token, expires_at }) => {
        localStorage.setItem('fg_panel_token', token);
        localStorage.setItem('fg_panel_expires', String(expires_at));
      }, auth);

      // Rules page
      await page.goto(host + '/rules');
      await page.getByText('Neburst 日本').first().waitFor({ timeout: 15000 });
      await delay(300);
      const rulesScroll = await page.evaluate(() => document.documentElement.scrollWidth);
      const rulesHasGeo = await page.evaluate(() => document.body.innerText.includes('IP to ASN Lite by DB-IP'));
      assert.equal(rulesHasGeo, false, `规则页不应显示离线数据署名 (${width})`);
      if (width === 375) assert.ok(rulesScroll <= 376, `规则页 375 出现横向滚动: ${rulesScroll}`);
      await page.screenshot({ path: join(shots, `rules-${width}.png`) });

      // Nodes page
      await page.goto(host + '/nodes');
      await page.getByText('BandwagonHost 洛杉矶').first().waitFor({ timeout: 15000 });
      await delay(300);
      const nodesScroll = await page.evaluate(() => document.documentElement.scrollWidth);
      const nodesHasGeo = await page.evaluate(() => document.body.innerText.includes('IP to ASN Lite by DB-IP'));
      assert.equal(nodesHasGeo, false, `节点页不应显示离线数据署名 (${width})`);
      if (width === 375) {
        assert.ok(nodesScroll <= 376, `节点页 375 出现横向滚动: ${nodesScroll}`);
      } else {
        const lastSeenTh = await page.locator('th', { hasText: '最后在线' }).first().boundingBox();
        const delBtn = await page.locator('tbody button', { hasText: '删除' }).first().boundingBox();
        assert.ok(lastSeenTh && lastSeenTh.width >= 80, `最后在线表头过窄 (${width}): ${JSON.stringify(lastSeenTh)}`);
        assert.ok(delBtn && delBtn.width >= 24 && delBtn.x + delBtn.width <= width, `删除按钮被截断 (${width}): ${JSON.stringify(delBtn)}`);
      }
      await page.screenshot({ path: join(shots, `nodes-${width}.png`) });

      if (width === 1440) {
        // Hover IPv4 cell on BandwagonHost 洛杉矶 to show IPv4 + IPv6 + 归属地 + ASN
        await page.locator('.node-ip-trigger', { hasText: '1.1.1.1' }).first().hover();
        await page.locator('.node-ip-pop').waitFor({ state: 'visible', timeout: 5000 });
        const popText = await page.locator('.node-ip-pop').innerText();
        assert.ok(popText.includes('IPv4') && popText.includes('IPv6') && popText.includes('归属地') && popText.includes('ASN'), `悬停内容不全: ${popText}`);
        await page.screenshot({ path: join(shots, 'nodes-ip-hover-1440.png') });
        report.ip_hover_text = popText;
      }

      if (width === 1440 || width === 375) {
        await page.goto(host + '/settings');
        await page.getByText('离线 IP 数据').first().waitFor({ timeout: 15000 });
        await page.getByText('IP to ASN Lite by DB-IP').first().waitFor({ timeout: 15000 });
        await delay(300);
        const setScroll = await page.evaluate(() => document.documentElement.scrollWidth);
        const setHasGeo = await page.evaluate(() => document.body.innerText.includes('IP to ASN Lite by DB-IP') && document.body.innerText.includes('ip2region'));
        assert.equal(setHasGeo, true, `系统设置页缺少离线数据署名 (${width})`);
        if (width === 375) assert.ok(setScroll <= 376, `系统设置页 375 出现横向滚动: ${setScroll}`);
        await page.screenshot({ path: join(shots, `settings-${width}.png`) });
      }
      report.layouts[width] = { rulesScroll, nodesScroll };
      await page.close();
    }
  } finally {
    await b.close();
  }
  await writeFile(join(shots, 'ui-agents-result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report));
} finally {
  spawnSync('sudo', ['pkill', '-f', 'fwd-agent']);
  spawnSync('docker', ['rm', '-f', container]);
}
