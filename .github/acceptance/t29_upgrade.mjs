import fs from 'node:fs';
import path from 'node:path';
import { chromium } from 'playwright';

const BASE = process.env.BASE_URL || 'http://127.0.0.1:18888';
const USER = process.env.ADMIN_USER || 'acceptance';
const PASS = process.env.ADMIN_PASS || 'AcceptancePass123!';
const OUT_DIR = process.env.OUT_DIR || '/tmp/t29-shots';
fs.mkdirSync(OUT_DIR, { recursive: true });

async function apiLogin() {
  const res = await fetch(`${BASE}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: USER, password: PASS }),
  });
  if (!res.ok) throw new Error(`login failed: ${res.status} ${await res.text()}`);
  const data = await res.json();
  return data.token;
}

async function apiGet(token, urlPath) {
  const res = await fetch(`${BASE}${urlPath}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!res.ok) throw new Error(`GET ${urlPath} failed: ${res.status}`);
  return res.json();
}

const mockNodes = [
  {
    id: 1,
    name: '香港 BGP 入口-01',
    remark: '主力中转节点',
    ip: '154.21.188.142',
    version: '2.4.3',
    agent_version: '2.4.3',
    core_version: '2.9.6',
    online: true,
    rule_count: 14,
    active_rules: 14,
    rx_bytes: 128849018880,
    tx_bytes: 257698037760,
    cpu_percent: 12.4,
    mem_percent: 31.2,
    last_seen: Math.floor(Date.now() / 1000) - 5,
    created_at: Math.floor(Date.now() / 1000) - 86400 * 30,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
  },
  {
    id: 2,
    name: '东京 IIJ 媒体专线节点',
    remark: '日本东京高带宽出口',
    ip: '2400:8902::f03c:93ff:fe41:8a2c',
    version: '2.4.3',
    agent_version: '2.4.3',
    core_version: '2.9.6',
    online: true,
    rule_count: 8,
    active_rules: 8,
    rx_bytes: 64424509440,
    tx_bytes: 96636764160,
    cpu_percent: 8.1,
    mem_percent: 24.5,
    last_seen: Math.floor(Date.now() / 1000) - 12,
    created_at: Math.floor(Date.now() / 1000) - 86400 * 20,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
  },
  {
    id: 3,
    name: '新加坡阿里云精品线路',
    remark: '东南亚低延迟落地',
    ip: '47.245.102.219',
    version: '2.4.3',
    agent_version: '2.4.3',
    core_version: '2.9.6',
    online: true,
    rule_count: 6,
    active_rules: 6,
    rx_bytes: 21474836480,
    tx_bytes: 32212254720,
    cpu_percent: 5.3,
    mem_percent: 19.8,
    last_seen: Math.floor(Date.now() / 1000) - 18,
    created_at: Math.floor(Date.now() / 1000) - 86400 * 10,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
  },
  {
    id: 4,
    name: '美西洛杉矶 CN2 GIA 备用',
    remark: '跨洋容灾节点',
    ip: '198.51.100.204',
    version: '2.4.3',
    agent_version: '2.4.3',
    core_version: '2.9.6',
    online: false,
    rule_count: 2,
    active_rules: 0,
    rx_bytes: 4294967296,
    tx_bytes: 5368709120,
    cpu_percent: 0,
    mem_percent: 0,
    last_seen: Math.floor(Date.now() / 1000) - 3600,
    created_at: Math.floor(Date.now() / 1000) - 86400 * 5,
    upgrade: { state: 'idle', msg: '', target: '', updated_at: 0 },
    upgrade_available: false,
  },
];

const browser = await chromium.launch({ headless: true });
const context = await browser.newContext({ viewport: { width: 1470, height: 900 } });
const page = await context.newPage();

try {
  // 1. Login via UI
  await page.goto(`${BASE}/login`, { waitUntil: 'networkidle' });
  await page.fill('input[placeholder*="用户名"], input[type="text"]', USER);
  await page.fill('input[placeholder*="密码"], input[type="password"]', PASS);
  await page.click('button[type="submit"], button:has-text("登录")');
  await page.waitForURL((u) => !u.pathname.includes('/login'), { timeout: 20000 });

  // 2. Navigate to /settings and check for update
  await page.goto(`${BASE}/settings`, { waitUntil: 'networkidle' });
  const card = page.locator('[data-testid="system-update-settings"]');
  await card.waitFor({ state: 'visible', timeout: 15000 });

  const checkBtn = card.locator('button:has-text("检查更新")');
  await checkBtn.click();

  await page.waitForFunction(
    () => {
      const el = document.querySelector('[data-testid="system-update-settings"]');
      return el && el.textContent.includes('2.4.3') && el.textContent.includes('可升级');
    },
    { timeout: 30000 }
  );

  const tokenBefore = await apiLogin();
  const statusBefore = await apiGet(tokenBefore, '/api/system/update');
  console.log('BEFORE_UPDATE_STATUS:', JSON.stringify(statusBefore));
  if (statusBefore.current !== '2.4.2' || statusBefore.latest !== '2.4.3' || !statusBefore.available) {
    throw new Error(`Unexpected pre-upgrade status: ${JSON.stringify(statusBefore)}`);
  }

  await page.screenshot({ path: path.join(OUT_DIR, 'upgrade-before.png'), fullPage: false });

  // 3. Track auto-refresh & trigger online upgrade
  let loadEventsAfterTrigger = 0;
  let triggerActive = false;
  page.on('load', () => {
    if (triggerActive) loadEventsAfterTrigger++;
  });

  const upgradeBtn = card.locator('button:has-text("立即升级")');
  await upgradeBtn.click();
  const confirmBtn = page.locator('.n-dialog button:has-text("立即升级")');
  await confirmBtn.waitFor({ state: 'visible', timeout: 10000 });

  triggerActive = true;
  await confirmBtn.click();
  console.log('Upgrade triggered, waiting for auto-refresh and 2.4.3...');

  // Wait for auto-refresh + 2.4.3 to appear on the page
  const deadline = Date.now() + 180000;
  let upgradedUi = false;
  while (Date.now() < deadline) {
    try {
      const text = await page.evaluate(() => {
        const el = document.querySelector('[data-testid="system-update-settings"]');
        return el ? el.textContent : '';
      });
      if (loadEventsAfterTrigger > 0 && text.includes('2.4.3') && text.includes('已是最新')) {
        upgradedUi = true;
        break;
      }
    } catch {
      // Expected during page navigation / server restart
    }
    await page.waitForTimeout(1500);
  }
  if (!upgradedUi) {
    throw new Error(`Upgrade did not auto-refresh to 2.4.3 within 180s (loadEvents=${loadEventsAfterTrigger})`);
  }
  await page.waitForTimeout(1000);
  await page.screenshot({ path: path.join(OUT_DIR, 'upgrade-after.png'), fullPage: false });

  // 4. Verify live API after upgrade
  const tokenAfter = await apiLogin();
  const statusAfter = await apiGet(tokenAfter, '/api/system/update');
  const infoAfter = await apiGet(tokenAfter, '/api/system/info');
  console.log('AFTER_UPDATE_STATUS:', JSON.stringify(statusAfter));
  console.log('AFTER_SYSTEM_INFO:', JSON.stringify(infoAfter));

  if (statusAfter.current !== '2.4.3') {
    throw new Error(`Expected current=2.4.3, got ${statusAfter.current}`);
  }
  if (statusAfter.running_from !== 'data') {
    throw new Error(`Expected running_from=data, got ${statusAfter.running_from}`);
  }

  // 5. Screenshot Nodes list at 1470px on the upgraded 2.4.3 UI
  await page.route('**/api/nodes', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(mockNodes),
      });
    } else {
      await route.continue();
    }
  });

  await page.setViewportSize({ width: 1470, height: 900 });
  await page.goto(`${BASE}/nodes`, { waitUntil: 'networkidle' });
  await page.waitForSelector('table', { timeout: 15000 });
  await page.waitForTimeout(600);

  const nodesMetrics = await page.evaluate(() => {
    const docScrollWidth = document.documentElement.scrollWidth;
    const tableWrap = document.querySelector('.table-wrap, .n-data-table-wrapper') || document.querySelector('table')?.parentElement;
    const headers = Array.from(document.querySelectorAll('thead th')).map((th) => ({
      text: th.textContent?.trim(),
      width: Math.round(th.getBoundingClientRect().width),
    }));
    const ipCells = Array.from(document.querySelectorAll('tbody tr')).map((tr) => {
      const tds = Array.from(tr.querySelectorAll('td'));
      return tds.map((td) => td.textContent?.trim()).join(' | ');
    });
    return {
      viewportWidth: window.innerWidth,
      docScrollWidth,
      tableWrapScrollWidth: tableWrap ? Math.round(tableWrap.scrollWidth) : 0,
      tableWrapClientWidth: tableWrap ? Math.round(tableWrap.clientWidth) : 0,
      headers,
      rowCount: ipCells.length,
    };
  });
  console.log('NODES_1470_METRICS:', JSON.stringify(nodesMetrics));
  await page.screenshot({ path: path.join(OUT_DIR, 'nodes-1470-after-upgrade.png'), fullPage: false });

  const uiResult = {
    before: {
      current: statusBefore.current,
      latest: statusBefore.latest,
      available: statusBefore.available,
      running_from: statusBefore.running_from,
    },
    after: {
      autoRefreshed: loadEventsAfterTrigger > 0,
      loadEventsAfterTrigger,
      current: statusAfter.current,
      running_from: statusAfter.running_from,
      available: statusAfter.available,
      version_from_info: infoAfter.version || infoAfter.panel_version || statusAfter.current,
    },
    nodes1470: nodesMetrics,
  };
  fs.writeFileSync(path.join(OUT_DIR, 't29-ui-result.json'), JSON.stringify(uiResult, null, 2));
} finally {
  await browser.close();
}
