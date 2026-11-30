# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:20-alpine AS frontend-build
WORKDIR /work
COPY . .
RUN export NODE_OPTIONS=--max-old-space-size=768 UV_THREADPOOL_SIZE=2 npm_config_jobs=2; \
    if [ -f frontend/package.json ]; then \
      cd frontend && npm ci && npm run build; \
    else \
      mkdir -p frontend/dist && cp backend/web/dist/index.html frontend/dist/index.html; \
    fi

FROM frontend-build AS frontend-gzip
RUN node <<'JS'
const fs = require('node:fs');
const path = require('node:path');
const { gzipSync, constants } = require('node:zlib');
function compress(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name);
    if (entry.isDirectory()) { compress(file); continue; }
    if (!entry.isFile() || file.endsWith('.gz')) continue;
    const data = fs.readFileSync(file);
    const compressed = gzipSync(data, { level: constants.Z_BEST_COMPRESSION });
    if (compressed.length < data.length) fs.writeFileSync(`${file}.gz`, compressed);
  }
}
compress('frontend/dist');
JS

FROM --platform=$BUILDPLATFORM alpine:3.24 AS ip-data
WORKDIR /src
RUN apk add --no-cache ca-certificates curl
COPY backend/internal/ipgeo/checksums.txt backend/internal/ipgeo/checksums.txt
COPY backend/internal/panel/cloudflare/ backend/internal/panel/cloudflare/
COPY scripts/fetch-ip-data.sh scripts/fetch-ip-data.sh
RUN sh scripts/fetch-ip-data.sh /out

FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine AS go-build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN GOMAXPROCS=2 GOFLAGS=-p=2 go mod download
COPY backend/ .
COPY AGENT_VERSION /tmp/AGENT_VERSION
COPY release/signing.pub /tmp/forward-go-signing.pub
COPY --from=ip-data /out/cloudflare/ ./internal/panel/cloudflare/
RUN rm -rf web/dist && mkdir -p web/dist
COPY --from=frontend-gzip /work/frontend/dist/ ./web/dist/
ARG VERSION=0.0.0-dev
ARG AGENT_VERSION=
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,id=forward-go-build,target=/root/.cache/go-build,sharing=locked \
    set -eu; export CGO_ENABLED=0 GOMAXPROCS=2 GOFLAGS=-p=2; \
    go test -p 2 -count=1 -run '^TestEmbeddedDist$' -v ./web; \
    keys=$(awk 'NF && $1 !~ /^#/ {print $1}' /tmp/forward-go-signing.pub | paste -sd, -); test -n "$keys"; \
    agent_ver="${AGENT_VERSION:-$(tr -d '[:space:]' < /tmp/AGENT_VERSION)}"; test -n "$agent_ver"; \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -p 2 -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.agentVersion=${agent_ver} -X forward-go/internal/seal.PublicKeys=$keys" -o /out/forward-go ./cmd/forward-go

FROM scratch AS panel-assets
COPY --from=go-build /out/forward-go /forward-go

FROM alpine:3.24
RUN apk add --no-cache tzdata ca-certificates \
    && addgroup -S -g 10001 forward-go \
    && adduser -S -D -H -u 10001 -G forward-go -s /sbin/nologin forward-go
# The entrypoint migrates existing bind mounts, then permanently drops root.
COPY --from=go-build /out/forward-go /usr/local/bin/forward-go
COPY dist/agent/ /opt/agent/
COPY --from=ip-data /out/geo/ /opt/ipgeo/
COPY CHANGELOG.md THIRD_PARTY_NOTICES.md /opt/forward-go/
COPY licenses/ /opt/forward-go/licenses/

RUN test -s /opt/agent/checksums.txt && test -s /opt/agent/signing.pub
ENTRYPOINT ["/usr/local/bin/forward-go"]
