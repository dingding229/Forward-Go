import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18648';
const shots = join(tmp, 't25-screens');
const dataDir = join(tmp, 't25-data');
const container = 'forward-go-t25-ui';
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
  '-e', 'LISTEN=127.0.0.1:18648', '-e', `PANEL_URL=${host}`, '-e', 'CHECK_UPDATE=false',
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t25:base',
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
  const connPayload = {
    total: 41000,
    items: [
      { ts: now - 5, node_id: 1, node_name: 'Neburst 日本', rule_id: 1, rule_name: '日本媒体专线', proto: 'tcp', src_ip: '113.87.160.18', src_port: 54210, ip_geo: { region: '中国 广东省 深圳市 电信', asn: 4134, as_name: 'CHINANET-BACKBONE No.31,Jin-rong Street' } },
      { ts: now - 12, node_id: 1, node_name: 'Neburst 日本', rule_id: 1, rule_name: '日本媒体专线', proto: 'udp', src_ip: '2606:4700:4700::1111', src_port: 41902, ip_geo: { region: '英国 England London Cloudflare, Inc.', asn: 13335, as_name: 'Cloudflare, Inc.' } },
    ],
    top_ips: [
      { ip: '113.87.160.18', count: 22757, last_seen: now - 5, ip_geo: { region: '中国 广东省 深圳市 电信', asn: 4134, as_name: 'CHINANET-BACKBONE No.31,Jin-rong Street' } },
      { ip: '2606:4700:4700::1111', count: 16126, last_seen: now - 12, ip_geo: { region: '英国 England London Cloudflare, Inc. Extra Long Region Name', asn: 13335, as_name: 'Cloudflare, Inc. Global Anycast Network' } },
      { ip: '1.1.1.1', count: 689, last_seen: now - 40, ip_geo: { region: '澳大利亚 Queensland Brisbane', asn: 13335, as_name: 'Cloudflare, Inc.' } },
      { ip: '198.51.100.42', count: 323, last_seen: now - 90, ip_geo: { region: '美国 California Los Angeles', asn: 25820, as_name: 'IT7 Networks Inc Long Organization Name' } },
    ],
  };

  const b = await chromium.launch({ headless: true });
  const report = {};
  try {
    for (const width of [1280, 1440, 1920, 375]) {
      const page = await b.newPage({ viewport: { width, height: width === 375 ? 812 : 960 } });
      await page.addInitScript(({ token, expires_at }) => {
        localStorage.setItem('fg_panel_token', token);
        localStorage.setItem('fg_panel_expires', String(expires_at));
      }, auth);
      await page.route('**/api/logs/connections/top-ips**', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(connPayload.top_ips),
      }));
      await page.route('**/api/logs/connections?*', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ total: connPayload.total, items: connPayload.items }),
      }));
      await page.goto(host + '/logs?tab=connections');
      await page.locator('.ip-count', { hasText: '22,757 次' }).waitFor({ timeout: 15000 });
      await delay(300);

      const metrics = await page.evaluate(() => {
        const card = document.querySelector('.top-ip-card');
        const cardRect = card.getBoundingClientRect();
        const counts = Array.from(document.querySelectorAll('.ip-count')).map(el => {
          const r = el.getBoundingClientRect();
          return { text: el.textContent.trim(), height: Math.round(r.height), rightOverflow: r.right > cardRect.right + 1 };
        });
        return {
          pageScroll: document.documentElement.scrollWidth,
          cardOverflow: card.scrollWidth > card.clientWidth + 1,
          counts,
        };
      });
      if (width === 375) assert.ok(metrics.pageScroll <= 376, `375 横向溢出: ${metrics.pageScroll}`);
      assert.equal(metrics.cardOverflow, false, `${width} top-ip-card 溢出`);
      for (const c of metrics.counts) {
        assert.ok(c.height <= 26, `${width} 次数换行: ${JSON.stringify(c)}`);
        assert.equal(c.rightOverflow, false, `${width} 次数超出卡片右边界: ${JSON.stringify(c)}`);
      }
      await page.screenshot({ path: join(shots, `logs-topip-${width}.png`) });
      report[width] = metrics;
      await page.close();
    }
  } finally {
    await b.close();
  }
  await writeFile(join(shots, 't25-result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report));
} finally {
  spawnSync('docker', ['rm', '-f', container]);
  spawnSync('sudo', ['rm', '-rf', dataDir]);
}
