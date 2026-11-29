import assert from 'node:assert/strict';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';

export async function verifyOfficialIP(page, api, shots) {
  const path = '/api/settings/ipdata';
  await page.setViewportSize({ width: 1440, height: 1080 });
  await page.goto('/settings');
  const card = page.getByTestId('ipdata-settings');
  const before = await api(path);
  assert.deepEqual(before.sources.map(s => s.key).sort(), ['dbip_asn', 'ip2region']);
  for (const item of before.sources) {
    await card.getByText(`版本：${item.version}`, { exact: true }).first().waitFor({ timeout: 10000 });
  }
  const accepted = page.waitForResponse(r => new URL(r.url()).pathname === `${path}/update` && r.request().method() === 'POST');
  await card.getByRole('button', {name: '立即更新', exact: true}).click();
  assert.equal((await accepted).status(), 202);
  const deadline = Date.now() + 150000;
  let after;
  do {
    await new Promise(resolve => setTimeout(resolve, 1000));
    after = await api(path);
  } while (after.updating && Date.now() < deadline);
  const summary = o => ({ updating: o.updating, last_error: o.last_error || '',
    sources: o.sources.map(({key, version, origin, size}) => ({key, version, origin, size})) });
  await writeFile(join(shots, 'ip-official-results.json'), JSON.stringify({before: summary(before), after: summary(after)}, null, 2));
  console.log(`官方离线 IP 更新：${JSON.stringify(summary(after))}`);
  await page.screenshot({path: join(shots, 'ip-official-1440.png'), fullPage: true});
  assert.ok(!after.updating && !after.last_error, after.last_error || '官方源更新超时');
  for (const item of after.sources) assert.equal(item.origin, 'downloaded', `${item.key} 未切换到在线数据`);
}
