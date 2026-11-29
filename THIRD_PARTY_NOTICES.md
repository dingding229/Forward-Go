# Third-party notices

Forward-Go rebuilds the upstream Realm v2.9.6 source with local changes as `fwd-core`.
Source: https://github.com/zhboner/realm/tree/v2.9.6

MIT License

Copyright (c) 2020 zhboner

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## Offline IP data (panel image)

- **ip2region** — the Go XDB reader and the upstream IPv4/IPv6 XDB data at
  revision `f1781b7f9b7a17c96246433d83804404f0a22120`. Distributed under
  Apache License 2.0; the upstream license text is in `licenses/ip2region.txt`.
  Source: https://github.com/lionsoul2014/ip2region. Optional updates download
  the original XDB files from the same repository.
- **IP Geolocation by DB-IP** — IP to ASN Lite, licensed under
  [Creative Commons Attribution 4.0](https://creativecommons.org/licenses/by/4.0/).
  Source and required credit: https://db-ip.com/. Distribution uses the
  IPv4/IPv6 CSV snapshot at `sapics/ip-location-db` revision
  `12ef319c82cba6c079583a9317e2e96084fae1f6`, gzip-packaged without changing
  the source records. Optional updates use the original monthly MMDB file
  from https://download.db-ip.com/. DB-IP also asks web applications to link
  back to DB-IP on pages that display or use its results (see https://db-ip.com/db/lite.php).
- **Cloudflare IP ranges** — official lists from https://www.cloudflare.com/ips-v4
  and https://www.cloudflare.com/ips-v6, pinned by SHA-256 with a checked-in
  fallback. These lists identify network prefixes, not client locations.

## MaxMind DB reader

ISC License

Copyright (c) 2015, Gregory J. Oschwald <oschwald@gmail.com>

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES WITH
REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY
AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY SPECIAL, DIRECT,
INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES WHATSOEVER RESULTING FROM
LOSS OF USE, DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR
OTHER TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR
PERFORMANCE OF THIS SOFTWARE.
