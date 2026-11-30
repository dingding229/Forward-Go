#!/usr/bin/env bash
set -euo pipefail
arch=${1:?usage: core/build.sh ARCH OUT_DIR or --prepare OUT_DIR}
out=${2:?output directory required}
case "$arch" in
    amd64) target=x86_64-unknown-linux-musl ;;
    arm64) target=aarch64-unknown-linux-musl ;;
    --prepare) ;;
    *) exit 2 ;;
esac
out=$(mkdir -p "$out" && cd "$out" && pwd)
patch=$(cd "$(dirname "$0")" && pwd)/prepare.py
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
archive="$work/source.tar.gz"
curl --fail --silent --show-error --location --retry 3 --proto '=https' --proto-redir '=https' \
    https://codeload.github.com/zhboner/realm/tar.gz/refs/tags/v2.9.6 -o "$archive"
printf '%s  %s\n' 3d7c2c26165637d531d3d0bcbdf9f693e4e975c007df3d19c80dc41e6775f4f6 "$archive" | sha256sum -c -
mkdir "$work/src"
tar -xzf "$archive" -C "$work/src" --strip-components=1
cd "$work/src"
python3 "$patch"
if [[ $arch == --prepare ]]; then
    install -m 0644 Cargo.lock "$out/Cargo.lock"
    exit 0
fi
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$work/target}"
export RUSTFLAGS="--remap-path-prefix=$work=/src --remap-path-prefix=${CARGO_HOME:-$HOME/.cargo}=/cargo -Z location-detail=none -C target-feature=+crt-static"
export CARGO_BUILD_JOBS="${CARGO_BUILD_JOBS:-2}"
if [[ $arch == arm64 ]]; then
    # Native musl GCC accepts rustc's Cortex-A53 erratum linker option;
    # older Zig rejects it. Do not drop the hardware workaround.
    cc=${MUSL_CC:-musl-gcc}
    command -v "$cc" >/dev/null
    export CC_aarch64_unknown_linux_musl="$cc"
    export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER="$cc"
    cargo +nightly-2026-11-25 build --locked --release --target "$target" --no-default-features --features default-ring
else
    cargo +nightly-2026-11-25 zigbuild --locked --release --target "$target" --no-default-features --features default-ring
fi
install -m 0755 "$CARGO_TARGET_DIR/$target/release/fwd-core" "$out/fwd-core"
if strings "$out/fwd-core" | grep -iE 'rea[l]m|zhboner|kaminari|high efficiency relay|legacy config|listen_transport|remote_transport|extra_remotes|ipv6-only=|accept-mptcp=|send-proxy=|associate-timeout=|force enable tcp fast open|override default tcp keepalive|send through ip or address'; then
    echo 'upstream identifier leaked into executable' >&2
    exit 1
fi
readelf -h "$out/fwd-core" | grep 'Machine:'
if readelf -l "$out/fwd-core" | grep -q 'INTERP'; then
    echo 'unexpected dynamic loader' >&2
    exit 1
fi
