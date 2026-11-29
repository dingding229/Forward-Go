import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18688';
const shots = join(tmp, 't30-screens');
const dataDir = join(tmp, 't30-data');
const container = 'forward-go-t30-ui';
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
  '-e', 'LISTEN=127.0.0.1:18688', '-e', `PANEL_URL=${host}`, '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t30:base',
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
  const makeTopIps = n => Array.from({ length: n }, (_, i) => ({
    ip: `113.87.${100 + i}.${18 + i}`,
    count: Math.max(10, 22757 - i * 950),
    last_seen: now - i * 15,
    ip_geo: { region: '中国 广东省 深圳市 电信', asn: 4134, as_name: 'CHINANET-BACKBONE No.31,Jin-rong Street' },
  }));
  const makeDetails = n => Array.from({ length: n }, (_, i) => ({
    ts: now - i * 3,
    node_id: 1,
    node_name: '日本',
    rule_id: 1,
    rule_name: '东京媒体专线',
    proto: i % 2 === 0 ? 'tcp' : 'udp',
    src_ip: `113.87.${100 + (i % 20)}.${18 + (i % 20)}`,
    src_port: 30000 + i,
    ip_geo: { region: '中国 广东省 深圳市 电信', asn: 4134, as_name: 'CHINANET-BACKBONE No.31,Jin-rong Street' },
  }));

  const top20 = makeTopIps(20);
  const b = await chromium.launch({ headless: true });
  const report = {};
  try {
    // 1. 1470 wide: 100 details + 20 top IPs
    for (const scenario of [
      { name: '1470-full', width: 1470, height: 1050, details: makeDetails(100), total: 1200 },
      { name: '1470-few', width: 1470, height: 1050, details: makeDetails(3), total: 3 },
      { name: '375-mobile', width: 375, height: 812, details: makeDetails(5), total: 5 },
    ]) {
      const page = await b.newPage({ viewport: { width: scenario.width, height: scenario.height } });
      await page.addInitScript(({ token, expires_at }) => {
        localStorage.setItem('fg_panel_token', token);
        localStorage.setItem('fg_panel_expires', String(expires_at));
      }, auth);
      let sawLimit20 = false;
      await page.route('**/api/logs/connections/top-ips**', route => {
        if (new URL(route.request().url()).searchParams.get('limit') === '20') sawLimit20 = true;
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(top20) });
      });
      await page.route('**/api/logs/connections?*', route => route.fulfill({
        status: 200, contentType: 'application/json', body: JSON.stringify({ total: scenario.total, items: scenario.details }),
      }));
      await page.goto(host + '/logs?tab=connections');
      await page.locator('.ip-count', { hasText: '22,757 次' }).waitFor({ timeout: 15000 });
      await delay(300);

      assert.ok(sawLimit20, `${scenario.name}: top-ips 请求未携带 limit=20`);
      const m = await page.evaluate(() => {
        const card = document.querySelector('.top-ip-card');
        const list = document.querySelector('.top-ip-list');
        const right = document.querySelector('.conn-grid > div:nth-child(2)');
        const counts = Array.from(document.querySelectorAll('.ip-count')).map(el => Math.round(el.getBoundingClientRect().height));
        return {
          pageScroll: document.documentElement.scrollWidth,
          cardHeight: Math.round(card.getBoundingClientRect().height),
          rightHeight: Math.round(right.getBoundingClientRect().height),
          listScrollHeight: list.scrollHeight,
          listClientHeight: list.clientHeight,
          itemCount: document.querySelectorAll('.top-ip-card .ip-item').length,
          maxCountHeight: Math.max(...counts),
        };
      });
      assert.ok(m.maxCountHeight <= 26, `${scenario.name}: 次数换行 ${m.maxCountHeight}`);
      if (scenario.name === '1470-full') {
        assert.ok(m.cardHeight <= m.rightHeight + 2, `1470-full 左卡片超过右侧: ${JSON.stringify(m)}`);
      } else if (scenario.name === '1470-few') {
        assert.ok(m.cardHeight >= 440 && m.cardHeight <= 480, `1470-few 左卡片高度应在 ~460px: ${JSON.stringify(m)}`);
        assert.ok(m.listScrollHeight > m.listClientHeight, `1470-few 左侧列表应在卡片内滚动: ${JSON.stringify(m)}`);
      } else if (scenario.name === '375-mobile') {
        assert.ok(m.pageScroll <= 376, `375 横向溢出: ${m.pageScroll}`);
        assert.equal(m.itemCount, 10, `375 初始应最多显示 10 条: ${m.itemCount}`);
        await page.getByText('展开全部（共 20 条）').waitFor({ state: 'visible', timeout: 5000 });
      }
      await page.screenshot({ path: join(shots, `logs-${scenario.name}.png`) });
      report[scenario.name] = m;
      await page.close();
    }
  } finally {
    await b.close();
  }
  await writeFile(join(shots, 't30-result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report));
} finally {
  spawnSync('docker', ['rm', '-f', container]);
  spawnSync('sudo', ['rm', '-rf', dataDir]);
}
