#!/usr/bin/env bash
set -euo pipefail
umask 077

fixture=$PWD/.github/acceptance/fixture.py
tamper_gen=$PWD/.github/acceptance/gen_tamper.go
root=$RUNNER_TEMP/t23-src
out=$RUNNER_TEMP/t23-bundles
bins=$RUNNER_TEMP/t23-binaries
mkdir -p "$root" "$out" "$bins" "$RUNNER_TEMP/t23-screens" "$RUNNER_TEMP/t23-browser" "$RUNNER_TEMP/t23-core"

# Install CJK font so headless Chromium renders Chinese cleanly for layout checks
sudo apt-get update -qq
sudo apt-get install -y -qq --no-install-recommends fonts-noto-cjk >/dev/null

# Run-scoped source copy only (never modifies repo source tree)
git archive HEAD | tar -xf - -C "$root"
python3 - "$root" <<'PY'
from pathlib import Path
import sys
root = Path(sys.argv[1])
for file, before, after in [
  ('backend/internal/panel/releases.go', 'https://api.github.com/repos/dingding229/forward-go/releases/latest', 'http://127.0.0.1:18617/latest'),
  ('backend/internal/panel/system_update.go', 'https://github.com/dingding229/Forward-Go/releases/download/v', 'http://127.0.0.1:18617/v'),
  ('backend/internal/origin/http.go', 'func HTTPS(u *url.URL) bool {', 'func HTTPS(u *url.URL) bool {\n if u.Scheme == "http" && u.Host == "127.0.0.1:18617" && u.User == nil && u.Fragment == "" { return true }'),
]:
    p = root / file
    s = p.read_text()
    if s.count(before) != 1:
        raise SystemExit(f'验收构建注入锚点异常：{file}')
    p.write_text(s.replace(before, after))
PY

cd "$root"
export GOMAXPROCS=2 GOFLAGS=-p=2
for arch in amd64 arm64; do
  mkdir -p "$RUNNER_TEMP/t23-core/$arch"
  gh release download v2.3.3 --repo "$GITHUB_REPOSITORY" --pattern "fwd-core-linux-$arch" --dir "$RUNNER_TEMP/t23-core/$arch"
done
# Also download legacy v2.3.3 fwd-agent for backward-compatibility test
gh release download v2.3.3 --repo "$GITHUB_REPOSITORY" --pattern "fwd-agent-linux-amd64" --dir "$RUNNER_TEMP/t23-core/v233"
chmod 0755 "$RUNNER_TEMP/t23-core/v233/fwd-agent-linux-amd64"

cd backend
credentials=$(go run ./cmd/forward-go keygen)
key=$(sed -n 's/^public_key=//p' <<< "$credentials")
seed=$(sed -n 's/^private_seed=//p' <<< "$credentials")
unset credentials
test -n "$key" && test -n "$seed"
echo "::add-mask::$seed"
printf '%s\n' "$key" > ../release/signing.pub

make_dist() {
  local version=$1 arch
  mkdir -p ../dist/agent
  for arch in amd64 arm64; do
    mkdir -p "../dist/agent/$arch"
    install -m 0755 "$RUNNER_TEMP/t23-core/$arch/fwd-core-linux-$arch" "../dist/agent/$arch/fwd-core"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=$version -X forward-go/internal/seal.PublicKeys=$key" -o "../dist/agent/$arch/fwd-agent" ./cmd/fwd-agent
  done
  printf '%s\n' "$key" > ../dist/agent/signing.pub
  cp ../THIRD_PARTY_NOTICES.md ../dist/agent/
  RELEASE_SIGNING_KEY="$seed" go run ./cmd/release-assets -version "$version" -dir ../dist/agent -public ../release/signing.pub
  chmod -R a+rX ../dist/agent
}

build_image() {
  local version=$1 image=$2
  (cd ..; docker buildx build --progress plain --load --platform linux/amd64 --build-arg "VERSION=$version" --build-arg "AGENT_VERSION=$version" --tag "$image" .)
}

make_dist 2.4.0
install -m 0755 ../dist/agent/amd64/fwd-agent "$RUNNER_TEMP/t23-core/fwd-agent-240"
install -m 0755 ../dist/agent/amd64/fwd-core "$RUNNER_TEMP/t23-core/fwd-core-240"
build_image 2.4.0 forward-go-t23c:base

make_dist 2.4.1
build_image 2.4.1 forward-go-t23c:target

make_dist 2.4.2
build_image 2.4.2 forward-go-t23c:higher

# Extract valid 2.4.1 binaries & sign v2.4.1 bundle
mkdir -p "$bins/linux_amd64"
docker create --name forward-go-t23c-extract forward-go-t23c:target >/dev/null
docker cp forward-go-t23c-extract:/usr/local/bin/forward-go "$bins/linux_amd64/forward-go"
docker rm forward-go-t23c-extract >/dev/null
(cd ..; docker buildx build --progress plain --platform linux/arm64 --target panel-assets --build-arg VERSION=2.4.1 --build-arg AGENT_VERSION=2.4.1 --output "type=local,dest=$bins/linux_arm64" .)
make_dist 2.4.1
RELEASE_SIGNING_KEY="$seed" go run ./cmd/release-assets -version 2.4.1 -dir ../dist/agent -public ../release/signing.pub -panel-binaries "$bins" -panel-out "$out/v2.4.1-valid"

# Build crashing 2.4.1 binary (passes --selftest, exits immediately on --upgrade-worker)
cp -a cmd/forward-go/main.go "$RUNNER_TEMP/main.go.bak"
python3 - <<'PY'
from pathlib import Path
p = Path('cmd/forward-go/main.go')
s = p.read_text()
old = 'return panel.RunWorker(ctx, version, agentVersion)'
assert s.count(old) == 1
p.write_text(s.replace(old, '_ = ctx; return errors.New("acceptance simulated crash")'))
PY
mkdir -p "$RUNNER_TEMP/t23-crash-bins/linux_amd64" "$RUNNER_TEMP/t23-crash-bins/linux_arm64"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=2.4.1 -X main.agentVersion=2.4.1" -o "$RUNNER_TEMP/t23-crash-bins/linux_amd64/forward-go" ./cmd/forward-go
cp "$bins/linux_arm64/forward-go" "$RUNNER_TEMP/t23-crash-bins/linux_arm64/forward-go"
mv "$RUNNER_TEMP/main.go.bak" cmd/forward-go/main.go
RELEASE_SIGNING_KEY="$seed" go run ./cmd/release-assets -version 2.4.1 -dir ../dist/agent -public ../release/signing.pub -panel-binaries "$RUNNER_TEMP/t23-crash-bins" -panel-out "$out/v2.4.1-crash"

# Generate tamper variants using temporary test seed, then unset seed
mkdir -p cmd/gen-tamper
cp "$tamper_gen" cmd/gen-tamper/main.go
RELEASE_SIGNING_KEY="$seed" go run ./cmd/gen-tamper "$out/v2.4.1-valid" "$out"
rm -rf cmd/gen-tamper
unset seed

# Prepare active v2.4.1 symlink pointing to valid bundle initially
ln -sfn "$out/v2.4.1-valid" "$out/v2.4.1"
cat > "$out/latest" <<'JSON'
{"tag_name":"v2.4.1","draft":false,"prerelease":false,"published_at":"2026-11-29T00:00:00Z","body":"一次性验收用版本，不会发布。"}
JSON

# Start loopback fixture server (no artificial sleep needed for tamper/rollback tests)
nohup python3 "$fixture" "$out" --no-delay > "$RUNNER_TEMP/t23-fixture.log" 2>&1 &
printf '%s\n' "$!" > "$RUNNER_TEMP/t23-fixture.pid"
for _ in {1..40}; do curl -fsS --max-time 1 http://127.0.0.1:18617/latest -o /dev/null 2>/dev/null && break; sleep 0.1; done
curl -fsS --max-time 3 http://127.0.0.1:18617/latest -o /dev/null

# Install Playwright for browser UI & layout screenshots
cd "$RUNNER_TEMP/t23-browser"
npm install --no-audit --no-fund --save-exact playwright@1.56.1 >/dev/null
npx --no-install playwright install chromium >/dev/null
