#!/usr/bin/env bash
set -euo pipefail
umask 077

service=fwd-agent.service
unit=/etc/systemd/system/$service
cleanup=/etc/systemd/system/fwd-agent-cleanup.service
config=/etc/fwd-agent
state=/var/lib/fwd-agent
bin=/usr/local/bin
agent=fwd-agent
core=fwd-core

fail() { printf 'fwd-agent: %s\n' "$*" >&2; exit 1; }

# Service management needs the running host's systemd, not just the CLI.
[[ $EUID == 0 ]] || fail '请以 root 执行安装或卸载'
command -v systemctl >/dev/null && [[ -d /run/systemd/system ]] || fail '需要正在运行的 systemd'

if [[ ${1-} == --uninstall ]]; then
    [[ $# == 1 ]] || fail '--uninstall 不接受额外参数'
    if [[ -f $unit ]]; then systemctl disable --now "$service"; fi
    if [[ -f $cleanup ]]; then systemctl start fwd-agent-cleanup.service; fi
    if command -v nft >/dev/null; then
        tables=$(nft list tables)
        if grep -Fxq 'table inet fwd_agent' <<<"$tables"; then nft delete table inet fwd_agent; fi
    fi
    rm -f -- /etc/systemd/system/fwd-agent.service.d/50-forward-go-hardening.conf
    rmdir /etc/systemd/system/fwd-agent.service.d 2>/dev/null || true
    if [[ -f $config/core-user.created ]]; then
        if getent passwd fwd-core >/dev/null; then userdel fwd-core; fi
        if getent group fwd-core >/dev/null; then groupdel fwd-core; fi
    fi
    rm -f -- "$unit" "$cleanup" "$bin/$agent" "$bin/$core" "$bin/$agent.bak" "$bin/$core.bak"
    rm -rf -- "$config" "$state"
    systemctl daemon-reload
    systemctl reset-failed "$service" 2>/dev/null || true
    printf 'fwd-agent 已卸载\n'
    exit 0
fi

panel=''
token=''
allow_dev=0
trust_profile='@FWD_TRUST_PROFILE@'
public_keys='@FWD_PUBLIC_KEYS@'
while (( $# )); do
    case $1 in
        --allow-dev-key) allow_dev=1; shift; continue ;;
        --panel) [[ $# -ge 2 ]] || fail '缺少 --panel 的值'; panel=$2 ;;
        --token) [[ $# -ge 2 ]] || fail '缺少 --token 的值'; token=$2 ;;
        *) fail '用法：--panel URL --token TOKEN，或 --uninstall' ;;
    esac
    shift 2
done
while [[ $panel == */ ]]; do panel=${panel%/}; done
[[ $panel =~ ^https?://[^/]+ && $panel != *[[:cntrl:][:space:]]* && $panel != *'"'* && $panel != *\\* && $panel != *'?'* && $panel != *'#'* && $panel != *'@'* ]] || fail '--panel 必须为有效的 HTTP(S) 地址'
[[ $token =~ ^[0-9a-fA-F]{32}$ ]] || fail '--token 必须为 32 位十六进制值'

case $(uname -m) in
    x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) fail '仅支持 amd64 和 arm64' ;;
esac
command -v curl >/dev/null || fail '需要 curl'
command -v sha256sum >/dev/null || fail '需要 sha256sum'
command -v openssl >/dev/null || fail '需要支持 Ed25519 的 OpenSSL 3'
case $trust_profile in
    edge) (( allow_dev == 1 )) || fail 'edge 测试密钥需显式指定 --allow-dev-key；勿用于生产' ;;
    official) ;;
    *) fail '面板未配置分发签名' ;;
esac

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
fetch() {
    curl --fail --silent --show-error --location --globoff --proto '=http,https' --proto-redir "=${panel%%:*}" --connect-timeout 10 --max-time 120 "$@"
}
fetch "$panel/agent/checksums.txt" -o "$work/checksums"
release=$(sed -n 's/^# version=//p' "$work/checksums")
[[ $release =~ ^[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.+-]+)?$ ]] || fail '分发版本无效'
IFS=, read -r -a keys <<< "$public_keys"
(( ${#keys[@]} >= 1 && ${#keys[@]} <= 2 )) || fail '签名公钥未配置'
# Authenticate the first executable without trusting code just downloaded.
verify_artifact() {
    local tool=$1 sum=$2 listed=$3 signed_version signature extra key
    read -r signed_version signature extra < "$work/$tool.sig"
    [[ $signed_version == "$release" && $signature == "$listed" && -z $extra ]] || return 1
    printf '%s' "$signature" | base64 -d > "$work/sig" || return 1
    printf 'Forward-Go distribution v1\n%s\n%s\n%s\n%s\n' "$tool" "$arch" "$release" "$sum" > "$work/message"
    for key in "${keys[@]}"; do
        # RFC 8410 SubjectPublicKeyInfo prefix for a raw 32-byte Ed25519 key.
        { printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'; printf '%s' "$key" | base64 -d; } > "$work/pub.der" || return 1
        if openssl pkeyutl -verify -pubin -keyform DER -inkey "$work/pub.der" -rawin -in "$work/message" -sigfile "$work/sig" >/dev/null 2>&1; then return 0; fi
    done
    return 1
}
for tool in "$agent" "$core"; do
    read -r sum listed < <(awk -v file="$arch/$tool" '$2 == file && NF == 3 {print $1, $3}' "$work/checksums") || fail "$tool 缺少签名"
    [[ $sum =~ ^[0-9a-f]{64}$ && $listed =~ ^[A-Za-z0-9+/]{86}==$ ]] || fail "$tool 校验清单无效"
    fetch "$panel/agent/download/$tool?arch=$arch" -o "$work/$tool"
    fetch "$panel/agent/download/$tool?arch=$arch&sig=1" -o "$work/$tool.sig"
    printf '%s  %s\n' "$sum" "$work/$tool" | sha256sum -c - >/dev/null || fail "$tool 校验失败"
    verify_artifact "$tool" "$sum" "$listed" || fail "$tool 签名校验失败"
done
chmod 0755 "$work/$agent"
"$work/$agent" verify "$work/$core" "$work/$core.sig"
[[ $("$work/$agent" --selftest) == "$release" ]] || fail '被控版本与签名不一致'

if ! command -v nft >/dev/null; then
    if command -v apt-get >/dev/null; then
        apt-get update </dev/null
        DEBIAN_FRONTEND=noninteractive apt-get install -y nftables </dev/null
    elif command -v dnf >/dev/null; then dnf -y install nftables </dev/null
    elif command -v yum >/dev/null; then yum -y install nftables </dev/null
    elif command -v apk >/dev/null; then apk add --no-cache nftables </dev/null
    else fail '请先安装 nftables'
    fi
    command -v nft >/dev/null || fail '安装后找不到 nft'
fi

printf 'PANEL_URL="%s"\nNODE_TOKEN="%s"\n' "$panel" "$token" > "$work/agent.env"
cat > "$work/service" <<'UNIT'
[Unit]
Description=Forwarding node agent
Wants=network-online.target
After=network-online.target
OnSuccess=fwd-agent-cleanup.service
OnFailure=fwd-agent-cleanup.service
StartLimitIntervalSec=60
StartLimitBurst=8

[Service]
Type=simple
EnvironmentFile=/etc/fwd-agent/agent.env
StateDirectory=fwd-agent
StateDirectoryMode=0700
ExecStartPre=/bin/sh -c 'if [ -x /usr/local/bin/fwd-agent.bak ]; then exec /usr/local/bin/fwd-agent.bak --recover; fi'
ExecStart=/usr/local/bin/fwd-agent
ExecStopPost=/usr/local/bin/fwd-agent --cleanup
KillMode=process
TimeoutStopSec=15
Restart=always
RestartSec=3
LimitNOFILE=1048576
SyslogIdentifier=fwd-agent

[Install]
WantedBy=multi-user.target
UNIT

cat > "$work/cleanup" <<'UNIT'
[Unit]
Description=Clean up a stopped forwarding node agent

[Service]
Type=oneshot
EnvironmentFile=-/etc/fwd-agent/agent.env
ExecStart=/usr/local/bin/fwd-agent --cleanup-inactive
UNIT

# Older managers cannot run OnSuccess when a queued auto-restart is stopped.
# Use cgroup-backed cleanup there; a main-process restart may interrupt traffic.
manager=$(systemctl --version)
if [[ $manager =~ ^systemd[[:space:]]+([0-9]{1,6})([^0-9]|$) ]] && (( 10#${BASH_REMATCH[1]} >= 249 )); then
    legacy=0
else
    legacy=1
    sed -i '/^OnSuccess=/d; /^OnFailure=/d; s/^KillMode=process$/KillMode=mixed/; s/ --cleanup$/ --cleanup-legacy/' "$work/service"
    printf 'fwd-agent: systemd < 249，启用兼容停止；更新或重启可能短暂中断\n' >&2
fi

# Only interrupt the running service after both downloads have been verified.
if [[ -f $unit ]]; then systemctl stop "$service"; fi
install -d -m 0700 -- "$config" "$state"
if ! cmp -s "$work/agent.env" "$config/agent.env"; then
    # Never restore a previous node's rules or use its report sequence for a
    # different panel/token. An upgrade with identical credentials keeps them.
    rm -f -- "$state/state.json"
fi
rm -f -- "$bin/$agent.bak" "$bin/$core.bak" "$state/bin/$agent.bak" "$state/bin/$core.bak" "$state/update/transaction.json"
# Install via the historical path temporarily; the verified agent migrates
# these files to its private update directory and restores the entry links.
rm -f -- "$bin/$agent" "$bin/$core"
install -m 0755 -- "$work/$agent" "$bin/$agent"
install -m 0755 -- "$work/$core" "$bin/$core"
install -m 0600 -- "$work/agent.env" "$config/agent.env"
install -m 0644 -- "$work/service" "$unit"
if (( legacy == 0 )); then
    install -m 0644 -- "$work/cleanup" "$cleanup"
else
    rm -f -- "$cleanup"
fi
"$bin/$agent" --configure-service
systemctl daemon-reload
systemctl enable --now "$service"
printf 'fwd-agent 已安装或升级\n'
