import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { verifyOfficialIP } from './ip-official.mjs';

const host = 'http://127.0.0.1:18618';
const shots = join(process.env.RUNNER_TEMP, 't23-screens');
let headers = { 'Content-Type': 'application/json' };
async function api(path, data) {
  const response = await fetch(host + path, { headers, signal: AbortSignal.timeout(3000),
    ...(data === undefined ? {} : { method: 'POST', body: JSON.stringify(data) }) });
  assert.ok(response.ok, `${path} HTTP ${response.status}`);
  return response.json();
}
for (let i = 0; i < 60; i++) {
  if (await api('/api/auth/status').catch(() => null)) break;
  await new Promise(resolve => setTimeout(resolve, 500));
}
const logs = spawnSync('docker', ['logs', '--tail', '25', 'forward-go-t23b-base'], { encoding: 'utf8' });
const key = (logs.stdout + logs.stderr).match(/首次注册密钥:\s*([a-f0-9]{32})/)?.[1];
assert.ok(key, '无法读取一次性注册密钥');
const auth = await api('/api/auth/register', { setup_key: key, username: 'acceptance', password: randomBytes(24).toString('hex') });
assert.ok(auth.token, '未完成注册');
headers = { ...headers, Authorization: `Bearer ${auth.token}` };
const nodeName = '验收双栈节点一号';
const node = await api('/api/nodes', { name: nodeName, remark: '测试数据' });
await api('/api/rules', { name: '验收转发规则', node_id: node.id, listen_port: 30001,
  listen_addr: '127.0.0.1', remote: '127.0.0.1:30002', protocol: 'tcp', enabled: false });
const browser = await chromium.launch();
try {
  const page = await browser.newPage({ baseURL: host });
  await page.addInitScript(({ token, expires_at }) => {
    localStorage.setItem('fg_panel_token', token);
    localStorage.setItem('fg_panel_expires', String(expires_at));
  }, auth);
  const ip = page.getByTestId('ipdata-settings');
  const problems = [];
  async function needs(label, check) {
    try { await check(); } catch (e) { problems.push(`${label}：${String(e).split('\n')[0]}`); }
  }
  async function fits(locator, clip) {
    await locator.scrollIntoViewIfNeeded({ timeout: 4000 });
    const [a, b] = await Promise.all([locator.boundingBox(), clip.boundingBox()]);
    assert.ok(a && b && a.x >= b.x - 2 && a.x + a.width <= b.x + b.width + 2,
      `元素被表格边缘截断（元素 ${JSON.stringify(a)}，表格 ${JSON.stringify(b)}）`);
    assert.ok(await locator.evaluate(el => Array.from(el.querySelectorAll('span, button')).every(
      e => !e.clientWidth || e.scrollWidth <= e.clientWidth + 2)), '元素内部文字被截断');
  }
  for (const width of [1280, 1440, 1920, 375]) {
    await page.setViewportSize({ width, height: 1080 });
    for (const view of ['nodes', 'rules', 'settings', 'logs', `nodes/${node.id}`]) {
      if (view.includes('/') && width !== 1440) continue;
      if (view === 'logs' && width !== 1440) continue;
      await page.goto(`${host}/${view}`);
      const isSettings = view === 'settings';
      const isNodes = view === 'nodes';
      const isRules = view === 'rules';
      const table = page.locator(isNodes ? '.nodes-table' : '.rule-table');
      const name = page.getByText(nodeName, { exact: true }).first();
      if (isSettings) await ip.locator('.source-item').nth(1).waitFor({ timeout: 8000 });
      if (isNodes || isRules) await name.waitFor({ timeout: 8000 });
      if (isNodes || isRules || isSettings) await page.screenshot({ path: join(shots, `${view}-${width}-起始.png`), fullPage: true });
      await needs(`${view} ${width} 页面横向溢出`, async () => {
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
      });
      await needs(`${view} ${width} 署名位置`, async () => {
        assert.equal(await page.locator('a[href*="lionsoul2014/ip2region"]').count(), Number(isSettings));
      });
      if (width > 375 && isNodes) {
        for (const title of ['最后在线', '操作']) await needs(`${width} 节点 ${title}`, () => fits(table.getByRole('columnheader', {name: title, exact: true}), table));
        await needs(`${width} 节点删除`, () => fits(table.getByRole('button', { name: '删除', exact: true }), table));
        await page.screenshot({ path: join(shots, `nodes-${width}-右侧.png`), fullPage: true });
      } else if (width > 375 && isRules) {
        await needs(`${width} 规则节点列`, () => fits(name, table));
      } else if (width === 375 && isNodes) {
        await needs('375 节点删除', () => fits(page.getByRole('button', { name: '删除', exact: true }), page.locator('.mobile-list')));
      }
    }
  }
  await writeFile(join(shots, 'layout-results.json'), JSON.stringify({ problems }, null, 2));
  for (const problem of problems) console.log(`版面不通过：${problem}`);
  await needs('离线 IP 官方源更新', () => verifyOfficialIP(page, api, shots));
  assert.equal(problems.length, 0, problems.join('；'));
} finally { await browser.close(); }
