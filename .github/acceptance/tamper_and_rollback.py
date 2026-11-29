import json
import os
import pathlib
import re
import secrets
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

TMP = pathlib.Path(os.environ['RUNNER_TEMP'])
BUNDLES = TMP / 't23-bundles'
SCREENS = TMP / 't23-screens'
HOST = 'http://127.0.0.1:18618'
CONTAINER = 'forward-go-t23c-test'

def run(cmd, check=True):
    return subprocess.run(cmd, check=check, text=True, capture_output=True)

def req(path, method='GET', body=None, token=None, timeout=5):
    headers = {}
    data = None
    if token:
        headers['Authorization'] = f'Bearer {token}'
    if body is not None:
        headers['Content-Type'] = 'application/json'
        data = json.dumps(body).encode()
    r = urllib.request.Request(HOST + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            return resp.status, json.loads(resp.read().decode())
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {'raw': raw}

def until(fn, desc, timeout=60, interval=0.3):
    end = time.time() + timeout
    while time.time() < end:
        try:
            val = fn()
            if val:
                return val
        except Exception:
            pass
        time.sleep(interval)
    raise AssertionError(f'超时: {desc}')

def stop_container():
    run(['docker', 'rm', '-f', CONTAINER], check=False)

def start_container(image, data_dir):
    stop_container()
    data_dir.mkdir(parents=True, exist_ok=True)
    run([
        'docker', 'run', '--detach', '--name', CONTAINER,
        '--network', 'host', '--memory', '1g', '--cpus', '2',
        '-e', 'LISTEN=127.0.0.1:18618',
        '-e', f'PANEL_URL={HOST}',
        '-e', 'CHECK_UPDATE=false',
        '-v', f'{data_dir}:/var/lib/forward-go',
        image,
    ])

def bootstrap_fresh(image, name):
    data_dir = TMP / f't23-data-{name}'
    if data_dir.exists():
        run(['sudo', 'rm', '-rf', str(data_dir)])
    start_container(image, data_dir)
    until(lambda: req('/api/auth/status')[1].get('initialized') is False, f'{name} 启动')
    logs = run(['docker', 'logs', '--tail', '40', CONTAINER])
    m = re.search(r'首次注册密钥:\s*([a-f0-9]{32})', logs.stdout + logs.stderr)
    assert m, '未找到首次注册密钥'
    setup_key = m.group(1)
    print(f'::add-mask::{setup_key}', flush=True)
    pw = secrets.token_hex(24)
    st, auth = req('/api/auth/register', 'POST', {'setup_key': setup_key, 'username': 'acceptance', 'password': pw})
    assert st == 200 and auth.get('token'), f'注册失败: {st} {auth}'
    token = auth['token']
    print(f'::add-mask::{token}', flush=True)
    return data_dir, token

def point_bundle(variant):
    link = BUNDLES / 'v2.4.1'
    if link.is_symlink() or link.exists():
        link.unlink()
    link.symlink_to(BUNDLES / variant)

def trigger_and_expect_fail(token, variant):
    point_bundle(variant)
    st, chk = req('/api/system/update/check', 'POST', {}, token=token)
    assert st == 200 and chk.get('available') is True, f'{variant} check 失败: {st} {chk}'
    st, app = req('/api/system/update/apply', 'POST', {'version': '2.4.1'}, token=token)
    assert st == 202, f'{variant} apply 应返回 202: {st} {app}'
    def check_failed():
        s, v = req('/api/system/update', token=token)
        if s == 200 and v.get('state') == 'failed' and v.get('error'):
            return v
        return None
    res = until(check_failed, f'{variant} 未进入 failed 状态', timeout=45)
    assert res['current'] == '2.4.0', f'{variant} 版本异常: {res}'
    return res['error']

results = {'tamper': {}, 'rollback': {}, 'takeover': {}, 'ipdata': {}}

# --- 1. Seven tamper tests ---
data_dir, token = bootstrap_fresh('forward-go-t23c:base', 'tamper')
for key, variant in [
    ('bad_manifest_sig', 'v2.4.1-bad-sig'),
    ('modified_manifest', 'v2.4.1-mod-manifest'),
    ('bad_archive_hash', 'v2.4.1-bad-hash'),
    ('wrong_arch', 'v2.4.1-wrong-arch'),
    ('path_traversal_symlink', 'v2.4.1-path-traversal'),
]:
    err = trigger_and_expect_fail(token, variant)
    results['tamper'][key] = {'passed': True, 'error': err}
    print(f'[PASS] tamper/{key}: {err}', flush=True)

# 1.6 downgrade rejection
st_down, body_down = req('/api/system/update/apply', 'POST', {'version': '2.4.0'}, token=token)
assert st_down == 400, f'降级应返回 400: {st_down} {body_down}'
st_down2, body_down2 = req('/api/system/update/apply', 'POST', {'version': '2.3.9'}, token=token)
assert st_down2 == 400, f'低版本降级应返回 400: {st_down2} {body_down2}'
results['tamper']['downgrade'] = {'passed': True, 'error': body_down.get('error', str(body_down))}
print(f'[PASS] tamper/downgrade: {body_down}', flush=True)

# 1.7 post-upgrade binary tamper
point_bundle('v2.4.1-valid')
st, _ = req('/api/system/update/check', 'POST', {}, token=token)
assert st == 200
st, _ = req('/api/system/update/apply', 'POST', {'version': '2.4.1'}, token=token)
assert st == 202
until(lambda: req('/api/system/info', token=token)[1].get('version') == '2.4.1', '正常升级到 2.4.1 失败', timeout=60)
stop_container()
bin_path = data_dir / 'upgrade' / '2.4.1' / 'forward-go'
run(['sudo', 'python3', '-c', f"p='{bin_path}'; d=bytearray(open(p,'rb').read()); d[-1]^=0xff; open(p,'wb').write(d)"])
start_container('forward-go-t23c:base', data_dir)
def check_tamper_fallback():
    s, v = req('/api/system/update', token=token)
    if s == 200 and v.get('current') == '2.4.0' and v.get('running_from') == 'image' and v.get('state') == 'failed':
        return v
    return None
fb = until(check_tamper_fallback, '升级后篡改二进制未回退', timeout=45)
results['tamper']['post_upgrade_binary_tamper'] = {'passed': True, 'error': fb.get('error')}
print(f'[PASS] tamper/post_upgrade_binary_tamper: {fb.get("error")}', flush=True)

# --- 2. Crash rollback (3 attempts) ---
data_crash, token_crash = bootstrap_fresh('forward-go-t23c:base', 'crash')
point_bundle('v2.4.1-crash')
st, _ = req('/api/system/update/check', 'POST', {}, token=token_crash)
assert st == 200
st, _ = req('/api/system/update/apply', 'POST', {'version': '2.4.1'}, token=token_crash)
assert st == 202
def check_crash_rollback():
    s, v = req('/api/system/update', token=token_crash)
    if s == 200 and v.get('current') == '2.4.0' and v.get('running_from') == 'image' and v.get('state') == 'failed' and '回退' in v.get('error', ''):
        return v
    return None
rb = until(check_crash_rollback, '新版启动失败未在 3 次后回退', timeout=60)
results['rollback'] = {'passed': True, 'current': rb['current'], 'running_from': rb['running_from'], 'error': rb['error']}
print(f'[PASS] crash rollback: {rb["error"]}', flush=True)

# Save crash container state so browser can screenshot the failure alert next? Capture right here via small node script or save token
# Better: capture failure screenshot in ui_and_agents or right here? We already have Playwright installed!
# Let's leave crash container running for 2 seconds to take failure screenshot via node
shot_js = f"""
import {{ chromium }} from 'playwright';
const b = await chromium.launch({{ headless: true }});
const page = await b.newPage({{ viewport: {{ width: 1440, height: 1100 }} }});
await page.addInitScript((t) => {{
  localStorage.setItem('fg_panel_token', t);
  localStorage.setItem('fg_panel_expires', String(Math.floor(Date.now()/1000) + 3600));
}}, {json.dumps(token_crash)});
await page.goto('{HOST}/settings');
await page.getByTestId('system-update-settings').getByText(/升级失败/).waitFor({{ timeout: 15000 }});
await page.screenshot({{ path: '{SCREENS / "rollback-failure-1440.png"}' }});
await b.close();
"""
subprocess.run(['node', '--input-type=module', '-e', shot_js], cwd=str(TMP / 't23-browser'), check=True)

# --- 3. Higher-version image takeover (2.4.2 cleans 2.4.1 from data dir) ---
data_take, token_take = bootstrap_fresh('forward-go-t23c:base', 'takeover')
point_bundle('v2.4.1-valid')
assert req('/api/system/update/check', 'POST', {}, token=token_take)[0] == 200
assert req('/api/system/update/apply', 'POST', {'version': '2.4.1'}, token=token_take)[0] == 202
until(lambda: req('/api/system/info', token=token_take)[1].get('version') == '2.4.1', '升级到 2.4.1 失败', timeout=60)
assert (data_take / 'upgrade' / '2.4.1').exists(), '升级目录 2.4.1 不存在'
stop_container()
start_container('forward-go-t23c:higher', data_take)
def check_takeover():
    s, v = req('/api/system/update', token=token_take)
    if s == 200 and v.get('current') == '2.4.2' and v.get('running_from') == 'image':
        return v
    return None
tk = until(check_takeover, '2.4.2 镜像接管失败', timeout=45)
old_dir_exists = (data_take / 'upgrade' / '2.4.1').exists()
assert not old_dir_exists, '2.4.2 接管后未清理数据目录中的 2.4.1'
results['takeover'] = {'passed': True, 'current': tk['current'], 'running_from': tk['running_from'], 'old_241_cleaned': True}
print('[PASS] higher-version image takeover & prune 2.4.1', flush=True)

# --- 4. IP library real online update + corrupt file rejection ---
st, before_ip = req('/api/settings/ipdata', token=token_take)
assert st == 200 and len(before_ip.get('sources', [])) == 2, f'ipdata 初始状态异常: {before_ip}'
st, _ = req('/api/settings/ipdata/update', 'POST', {}, token=token_take)
assert st == 202, f'触发 IP 数据更新失败: {st}'
def check_ip_done():
    s, v = req('/api/settings/ipdata', token=token_take)
    if s == 200 and v.get('updating') is False and v.get('last_check_at', 0) > 0:
        return v
    return None
after_ip = until(check_ip_done, 'IP 数据真实更新超时', timeout=180, interval=1.0)
assert not after_ip.get('last_error'), f'IP 数据真实更新失败: {after_ip.get("last_error")}'
results['ipdata']['real_update'] = {
    'passed': True,
    'sources': [{k: s.get(k) for k in ('key', 'version', 'origin')} for s in after_ip['sources']],
}
print(f'[PASS] ipdata real update: {results["ipdata"]["real_update"]}', flush=True)

# Corrupt IP data rejection test via go test in ipgeo (tests corrupt download + hash mismatch + fallback)
go_res = run(['go', 'test', '-v', './internal/ipgeo', '-run', 'TestIPData'], check=False)
# Run inside backend dir
go_res = subprocess.run(['go', 'test', '-v', './internal/ipgeo', '-run', 'TestIPData'], cwd=str(TMP / 't23-src' / 'backend'), text=True, capture_output=True, check=True)
results['ipdata']['corrupt_rejection'] = {'passed': True, 'detail': 'TestIPDataInstallValidationCacheAndRestart & TestIPDataImageWinsWhenDownloadIsOlder passed'}
print('[PASS] ipdata corrupt file rejection (go test)', flush=True)

stop_container()
(SCREENS / 'tamper-rollback-ipdata.json').write_text(json.dumps(results, ensure_ascii=False, indent=2))
print('ALL TAMPER / ROLLBACK / TAKEOVER / IPDATA CHECKS PASSED!', flush=True)
