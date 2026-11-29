import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18678';
const shots = join(tmp, 't28-screens');
const dataDir = join(tmp, 't28-data');
const container = 'forward-go-t28-ui';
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
  '-e', 'LISTEN=127.0.0.1:18678', '-e', `PANEL_URL=${host}`, '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t28:base',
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

  const now = Math.floor(Date.now() / 1000);
  const mockNodes = [
    { id: 1, name: '日本', remark: '东京 BGP', online: true, last_seen: now - 4, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'done', msg: '', target: '2.4.2', updated_at: now - 3600 }, upgrade_available: false, ip: '110.238.109.123', ipv4: '110.238.109.123', ipv6: '2400:6180:0:d0::123:4001', ipv4_geo: { region: '日本 东京', asn: 14061, as_name: 'DigitalOcean, LLC' }, ipv6_geo: { region: '日本 东京', asn: 14061, as_name: 'DigitalOcean, LLC' }, sys: { cpu: 12.4, mem_used: 480 << 20, mem_total: 1024 << 20, uptime: 86400, load1: 0.4, core_procs: 1, core_rss: 18 << 20 }, rule_count: 14, traffic_up: 128 * (1024 ** 3), traffic_down: 512 * (1024 ** 3), created_at: now - 86400, core_mode: 'merged', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 2, name: '香港', remark: 'CN2 GIA', online: true, last_seen: now - 9, agent_version: '2.4.1', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: true, ip: '87.83.108.156', ipv4: '87.83.108.156', ipv6: '', ipv4_geo: { region: '中国 香港', asn: 4809, as_name: 'CHINATELECOM-CN2' }, sys: { cpu: 26.6, mem_used: 620 << 20, mem_total: 1024 << 20, uptime: 43200, load1: 0.9, core_procs: 3, core_rss: 34 << 20 }, rule_count: 8, traffic_up: 64 * (1024 ** 3), traffic_down: 210 * (1024 ** 3), created_at: now - 86400, core_mode: 'per_rule', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 3, name: 'Tencent 广州', remark: '入口中转', online: true, last_seen: now - 2, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'done', msg: '', target: '2.4.2', updated_at: now - 1200 }, upgrade_available: false, ip: '119.29.188.245', ipv4: '119.29.188.245', ipv6: '', ipv4_geo: { region: '中国 广东省 广州市', asn: 45090, as_name: 'Tencent Cloud' }, sys: { cpu: 8.1, mem_used: 310 << 20, mem_total: 2048 << 20, uptime: 172800, load1: 0.2, core_procs: 1, core_rss: 14 << 20 }, rule_count: 22, traffic_up: 340 * (1024 ** 3), traffic_down: 890 * (1024 ** 3), created_at: now - 86400, core_mode: 'merged', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 4, name: 'BandwagonHost 洛杉矶 DC6', remark: '高配双栈专线', online: true, last_seen: now - 15, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: false, ip: '198.51.100.214', ipv4: '198.51.100.214', ipv6: '2606:4700:4700::1111', ipv4_geo: { region: '美国 洛杉矶', asn: 25820, as_name: 'IT7 Networks Inc' }, sys: { cpu: 4.5, mem_used: 290 << 20, mem_total: 1024 << 20, uptime: 99999, load1: 0.1, core_procs: 2, core_rss: 21 << 20 }, rule_count: 5, traffic_up: 12 * (1024 ** 3), traffic_down: 45 * (1024 ** 3), created_at: now - 86400, core_mode: 'per_rule', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 5, name: 'PortChannel Zero 新加坡', remark: '', online: true, last_seen: now - 31, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: false, ip: '203.0.113.208', ipv4: '203.0.113.208', ipv6: '', sys: { cpu: 19.2, mem_used: 512 << 20, mem_total: 1024 << 20, uptime: 55000, load1: 0.6, core_procs: 1, core_rss: 16 << 20 }, rule_count: 11, traffic_up: 88 * (1024 ** 3), traffic_down: 190 * (1024 ** 3), created_at: now - 86400, core_mode: 'merged', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 6, name: '德国法兰克福', remark: 'IPv6 专用节点', online: true, last_seen: now - 6, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: false, ip: '2a01:4f8:c010:abcd::1', ipv4: '', ipv6: '2a01:4f8:c010:abcd::1', ipv6_geo: { region: '德国 法兰克福', asn: 24940, as_name: 'Hetzner Online GmbH' }, sys: { cpu: 3.2, mem_used: 210 << 20, mem_total: 1024 << 20, uptime: 300000, load1: 0.1, core_procs: 1, core_rss: 11 << 20 }, rule_count: 3, traffic_up: 9 * (1024 ** 3), traffic_down: 18 * (1024 ** 3), created_at: now - 86400, core_mode: 'merged', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 7, name: '韩国首尔', remark: '低延迟游戏', online: true, last_seen: now - 11, agent_version: '2.4.2', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: false, ip: '175.45.176.239', ipv4: '175.45.176.239', ipv6: '', sys: { cpu: 31.8, mem_used: 790 << 20, mem_total: 1024 << 20, uptime: 72000, load1: 1.2, core_procs: 4, core_rss: 42 << 20 }, rule_count: 9, traffic_up: 54 * (1024 ** 3), traffic_down: 132 * (1024 ** 3), created_at: now - 86400, core_mode: 'per_rule', unhealthy_targets: 0, conns_dropped: 0 },
    { id: 8, name: '阿里云上海备用', remark: '离线测试', online: false, last_seen: now - 7200, agent_version: '2.4.0', core_version: '2.9.6', upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 }, upgrade_available: false, ip: '47.100.212.189', ipv4: '47.100.212.189', ipv6: '', sys: null, rule_count: 2, traffic_up: 3 * (1024 ** 3), traffic_down: 7 * (1024 ** 3), created_at: now - 86400, core_mode: 'per_rule', unhealthy_targets: 0, conns_dropped: 0 },
  ];

  const b = await chromium.launch({ headless: true });
  const report = {};
  try {
    for (const width of [1280, 1470, 1920, 375]) {
      const page = await b.newPage({ viewport: { width, height: width === 375 ? 812 : 960 } });
      await page.addInitScript(({ token, expires_at }) => {
        localStorage.setItem('fg_panel_token', token);
        localStorage.setItem('fg_panel_expires', String(expires_at));
      }, auth);
      await page.route('**/api/nodes', route => route.fulfill({
        status: 200, contentType: 'application/json', body: JSON.stringify(mockNodes),
      }));
      await page.goto(host + '/nodes');
      await page.getByText('Tencent 广州').first().waitFor({ timeout: 15000 });
      await delay(300);

      const pageScroll = await page.evaluate(() => document.documentElement.scrollWidth);
      if (width === 375) {
        assert.ok(pageScroll <= 376, `375 横向溢出: ${pageScroll}`);
        report[width] = { pageScroll };
      } else {
        const metrics = await page.evaluate(() => {
          const scroller = document.querySelector('.nodes-table .n-scrollbar-container') || document.querySelector('.nodes-table .n-data-table-base-table-body');
          const ths = Array.from(document.querySelectorAll('.nodes-table thead th')).map(th => ({
            title: th.textContent.trim(),
            width: Math.round(th.getBoundingClientRect().width),
          }));
          const ipCells = Array.from(document.querySelectorAll('.nodes-table .node-ip-trigger')).map(el => ({
            text: el.textContent.trim(),
            truncated: el.scrollWidth > el.clientWidth + 1,
          }));
          return {
            scrollWidth: scroller.scrollWidth,
            clientWidth: scroller.clientWidth,
            ths,
            ipCells,
          };
        });
        assert.ok(metrics.scrollWidth <= metrics.clientWidth + 1, `${width} 表格有横向滚动: ${JSON.stringify(metrics)}`);
        const nameCol = metrics.ths.find(t => t.title === '名称');
        assert.ok(nameCol && nameCol.width <= 220, `${width} 名称列过宽: ${nameCol?.width}`);
        if (width >= 1470) {
          for (const c of metrics.ipCells) {
            if (!c.text.includes(':')) {
              assert.equal(c.truncated, false, `${width} IPv4 被截断: ${JSON.stringify(c)}`);
            }
          }
        }
        report[width] = { pageScroll, scrollWidth: metrics.scrollWidth, clientWidth: metrics.clientWidth, ths: metrics.ths };
      }
      await page.screenshot({ path: join(shots, `nodes-${width}.png`) });
      await page.close();
    }
  } finally {
    await b.close();
  }
  await writeFile(join(shots, 't28-result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report));
} finally {
  spawnSync('docker', ['rm', '-f', container]);
  spawnSync('sudo', ['rm', '-rf', dataDir]);
}
