#!/bin/sh
set -eu

# Immutable upstream revisions; updating requires refreshing the checked-in hashes.
ip2region=https://raw.githubusercontent.com/lionsoul2014/ip2region/f1781b7f9b7a17c96246433d83804404f0a22120/data
dbip=https://raw.githubusercontent.com/sapics/ip-location-db/12ef319c82cba6c079583a9317e2e96084fae1f6/dbip-asn
geo_checks=$PWD/backend/internal/ipgeo/checksums.txt
cf_fallback=$PWD/backend/internal/panel/cloudflare
out=$1
mkdir -p "$out/geo" "$out/cloudflare"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
fetch() { curl --fail --silent --show-error --location --proto '=https' --retry 2 --connect-timeout 10 --max-time 120 "$@"; }
for family in 4 6; do
    name="ip2region_v$family.xdb"
    fetch "$ip2region/$name" -o "$name"
    name="dbip-asn-ipv$family.csv"
    fetch "$dbip/$name" -o "$name"
done
sha256sum -c "$geo_checks"
for name in ./*.xdb ./*.csv; do
    gzip -9n -c "$name" > "$out/geo/${name#./}.gz"
done
if fetch https://www.cloudflare.com/ips-v4 -o ips-v4 && fetch https://www.cloudflare.com/ips-v6 -o ips-v6 && sha256sum -c "$cf_fallback/checksums.txt"; then
    cp ips-v4 ips-v6 "$out/cloudflare/"
else
    echo 'Cloudflare download unavailable or changed; using the pinned checked-in snapshot.' >&2
    (cd "$cf_fallback" && sha256sum -c checksums.txt)
    cp "$cf_fallback/ips-v4" "$cf_fallback/ips-v6" "$out/cloudflare/"
fi
