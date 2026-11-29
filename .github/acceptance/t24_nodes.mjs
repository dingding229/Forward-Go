import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';

const tmp = process.env.RUNNER_TEMP;
const host = 'http://127.0.0.1:18618';
const shots = join(tmp, 't24-screens');
const dataDir = join(tmp, 't24-data');
const container = 'forward-go-t24-ui';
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
  '-v', `${dataDir}:/var/lib/forward-go`, 'forward-go-t24:base',
], { encoding: 'utf8' });
assert.equal(startRes.status, 0, startRes.stderr);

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

  const n1 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'Neburst 日本', remark: '双栈实测' }) });
  const n2 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'PortChannel Zero 香港', remark: 'v2.3.3 可更新' }) });
  const n3 = await req('/api/nodes', { method: 'POST', headers, body: JSON.stringify({ name: 'BandwagonHost 洛杉矶', remark: '公网双栈展示' }) });

  const d1 = join(tmp, 'agent-240-data'); mkdirSync(d1, { recursive: true });
  spawn('sudo', ['-E', join(tmp, 't24-core/fwd-agent-240')], {
    env: { ...process.env, PANEL_URL: 'http://localhost:18618', NODE_TOKEN: n1.token, CORE_BIN: join(tmp, 't24-core/fwd-core-240'), DATA_DIR: d1 },
    stdio: 'ignore',
  });
  await until(async () => (await req('/api/nodes', { headers })).find(n => n.id === n1.id)?.online, 'v2.4.0 被控上线');

  const d2 = join(tmp, 'agent-233-data'); mkdirSync(d2, { recursive: true });
  spawn('sudo', ['-E', join(tmp, 't24-core/v233/fwd-agent-linux-amd64')], {
    env: { ...process.env, PANEL_URL: 'http://127.0.0.1:18618', NODE_TOKEN: n2.token, CORE_BIN: join(tmp, 't24-core/fwd-core-240'), DATA_DIR: d2 },
    stdio: 'ignore',
  });
  await until(async () => (await req('/api/nodes', { headers })).find(n => n.id === n2.id)?.online, 'v2.3.3 被控上线');

  const pySql = `import glob, sqlite3, time
dbs = glob.glob('${dataDir}/*.db') + glob.glob('${dataDir}/*.sqlite')
c = sqlite3.connect(dbs[0])
c.execute("UPDATE nodes SET ip='1.1.1.1', ipv4='1.1.1.1', ipv6='2606:4700:4700::1111', last_seen=? WHERE id=?", (int(time.time())-9, ${n3.id}))
c.commit()`;
  assert.equal(spawnSync('sudo', ['python3', '-c', pySql], { encoding: 'utf8' }).status, 0);

  const b = await chromium.launch({ headless: true });
  const report = { widths: {}, dropdown: {} };
  try {
    for (const width of [1280, 1440, 1920, 375]) {
      const page = await b.newPage({ viewport: { width, height: width === 375 ? 812 : 960 } });
      await page.addInitScript(({ token, expires_at }) => {
        localStorage.setItem('fg_panel_token', token);
        localStorage.setItem('fg_panel_expires', String(expires_at));
      }, auth);
      await page.goto(host + '/nodes');
      await page.getByText('BandwagonHost 洛杉矶').first().waitFor({ timeout: 15000 });
      await delay(300);

      const pageScroll = await page.evaluate(() => document.documentElement.scrollWidth);
      if (width === 375) {
        assert.ok(pageScroll <= 376, `375 出现横向滚动: ${pageScroll}`);
        await page.screenshot({ path: join(shots, 'nodes-375.png') });
        report.widths[width] = { pageScroll };
      } else {
        const tblMetrics = await page.evaluate(() => {
          const scroller = document.querySelector('.nodes-table .n-scrollbar-container') || document.querySelector('.nodes-table .n-data-table-base-table-body');
          return scroller ? { scrollWidth: scroller.scrollWidth, clientWidth: scroller.clientWidth } : null;
        });
        assert.ok(tblMetrics, `未找到表格滚动容器 (${width})`);
        assert.ok(tblMetrics.scrollWidth <= tblMetrics.clientWidth + 1, `${width} 表格仍有横向滚动: ${JSON.stringify(tblMetrics)}`);
        const lastSeenTh = await page.locator('th', { hasText: '最后在线' }).first().boundingBox();
        const actionsTh = await page.locator('th', { hasText: '操作' }).first().boundingBox();
        const moreBtn = await page.locator('tbody button', { hasText: '更多' }).first().boundingBox();
        assert.ok(lastSeenTh && lastSeenTh.width >= 72 && lastSeenTh.x + lastSeenTh.width <= actionsTh.x + 2, `最后在线被挤出 (${width}): ${JSON.stringify({ lastSeenTh, actionsTh })}`);
        assert.ok(moreBtn && moreBtn.x + moreBtn.width <= width, `更多按钮被截断 (${width}): ${JSON.stringify(moreBtn)}`);
        await page.screenshot({ path: join(shots, `nodes-${width}.png`) });
        report.widths[width] = { pageScroll, ...tblMetrics, lastSeenWidth: Math.round(lastSeenTh.width) };

        if (width === 1280) {
          // Verify「更多」dropdown menu items & delete confirmation dialog
          await page.locator('tbody button', { hasText: '更多' }).first().click();
          await page.locator('.n-dropdown-menu').waitFor({ state: 'visible', timeout: 5000 });
          const menuText = await page.locator('.n-dropdown-menu').innerText();
          for (const item of ['安装', '编辑', '重置', '删除']) {
            assert.ok(menuText.includes(item), `更多下拉缺少「${item}」: ${menuText}`);
          }
          await delay(200);
          await page.screenshot({ path: join(shots, 'nodes-more-menu-1280.png') });
          // Click 编辑 to verify modal opens
          await page.locator('.n-dropdown-option', { hasText: '编辑' }).click();
          await page.getByText('编辑节点').waitFor({ state: 'visible', timeout: 5000 });
          await page.getByRole('button', { name: '取消' }).click();
          await delay(200);
          // Click 更多 -> 删除 to verify confirm dialog
          await page.locator('tbody button', { hasText: '更多' }).first().click();
          await page.locator('.n-dropdown-option', { hasText: '删除' }).click();
          await page.getByRole('button', { name: '确认删除' }).waitFor({ state: 'visible', timeout: 5000 });
          await page.screenshot({ path: join(shots, 'nodes-delete-confirm-1280.png') });
          await page.getByRole('button', { name: '取消' }).click();
          report.dropdown = { items: ['安装', '编辑', '重置', '删除'], editModalOpened: true, deleteConfirmOpened: true };
        }
      }
      await page.close();
    }
  } finally {
    await b.close();
  }
  await writeFile(join(shots, 't24-result.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report));
} finally {
  spawnSync('sudo', ['pkill', '-f', 'fwd-agent']);
  spawnSync('docker', ['rm', '-f', container]);
}
