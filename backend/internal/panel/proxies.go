package panel

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

const proxyRefreshInterval = 5 * time.Minute

var loopbackProxyDisplay = []string{"127.0.0.1", "::1"}

// A snapshot is immutable after publication. Only the selected default
// next-hops are trusted, never their subnets or fallback routes.
type autoProxySnapshot struct {
	gateways []netip.Addr
	display  []string
}

func (s *server) detectedProxies() []string {
	if snap := s.autoProxies.Load(); snap != nil {
		return snap.display
	}
	return loopbackProxyDisplay
}

const proxyRouteDir = "/proc/net"

var proxyRouteTables = [...]struct {
	name string
	v6   bool
}{{"route", false}, {"ipv6_route", true}}

type routeReadErrors [len(proxyRouteTables)]error
type routeWarningState [len(proxyRouteTables)]bool

func (w *routeWarningState) report(logger *slog.Logger, failures routeReadErrors) {
	for i, err := range failures {
		if err != nil && !w[i] {
			logger.Warn("无法读取该路由表的默认网关", "table", proxyRouteDir+"/"+proxyRouteTables[i].name, "error", err)
		}
		w[i] = err != nil
	}
}

func (s *server) publishAutoProxies(gateways []netip.Addr) {
	display := slices.Clone(loopbackProxyDisplay)
	var selected []netip.Addr
	for _, addr := range gateways {
		if addr.IsLoopback() || slices.Contains(selected, addr) {
			continue
		}
		selected = append(selected, addr)
		display = append(display, addr.String())
	}
	s.autoProxies.Store(&autoProxySnapshot{gateways: selected, display: display})
}

func (s *server) updateAutoProxies(routes fs.FS) routeReadErrors {
	gateways, failures := readDefaultGateways(routes)
	// Replace the whole snapshot using only the families that were read
	// successfully. Never carry a failed family's stale gateways forward.
	s.publishAutoProxies(gateways)
	return failures
}

func (s *server) refreshAutoProxies(ctx context.Context, routes fs.FS, warnings routeWarningState) {
	ticker := time.NewTicker(proxyRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			warnings.report(slog.Default(), s.updateAutoProxies(routes))
		}
	}
}

func readDefaultGateways(routes fs.FS) ([]netip.Addr, routeReadErrors) {
	var out []netip.Addr
	var failures routeReadErrors
	for i, route := range proxyRouteTables {
		f, err := routes.Open(route.name)
		if err != nil {
			// A kernel with IPv6 disabled need not have this proc entry.
			if !route.v6 || !errors.Is(err, fs.ErrNotExist) {
				failures[i] = err
			}
			continue
		}
		next, err := parseDefaultGateways(f, route.v6)
		f.Close()
		if err != nil {
			failures[i] = err
			continue
		}
		out = append(out, next...)
	}
	return out, failures
}

func parseDefaultGateways(r io.Reader, ipv6 bool) ([]netip.Addr, error) {
	const zero6 = "00000000000000000000000000000000"
	const upAndGateway, reject = 0x3, 0x200
	var out []netip.Addr
	var best uint64
	found := false
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) == 0 || (!ipv6 && f[0] == "Iface") {
			continue
		}
		var gateway, flags, metric string
		var metricBase int
		if ipv6 {
			if len(f) < 10 {
				return nil, fmt.Errorf("IPv6 路由列不完整")
			}
			if f[0] != zero6 || f[1] != "00" || f[2] != zero6 || f[3] != "00" || f[4] == zero6 {
				continue // only an unspecialized default route with a next-hop
			}
			gateway, flags, metric, metricBase = f[4], f[8], f[5], 16
		} else {
			if len(f) < 8 {
				return nil, fmt.Errorf("IPv4 路由列不完整")
			}
			if f[1] != "00000000" || f[7] != "00000000" || f[2] == "00000000" {
				continue
			}
			gateway, flags, metric, metricBase = f[2], f[3], f[6], 10
		}
		bits, err := strconv.ParseUint(flags, 16, 32)
		if err != nil {
			return nil, fmt.Errorf("默认路由标记无效: %w", err)
		}
		if bits&upAndGateway != upAndGateway || bits&reject != 0 {
			continue
		}
		cost, err := strconv.ParseUint(metric, metricBase, 32)
		if err != nil {
			return nil, fmt.Errorf("默认路由度量无效: %w", err)
		}
		b, err := hex.DecodeString(gateway)
		if err != nil || (ipv6 && len(b) != 16) || (!ipv6 && len(b) != 4) {
			return nil, fmt.Errorf("默认网关格式无效")
		}
		if !ipv6 {
			// /proc/net/route prints the in_addr's native-endian integer.
			binary.BigEndian.PutUint32(b, binary.NativeEndian.Uint32(b))
		}
		addr, _ := netip.AddrFromSlice(b)
		addr = addr.Unmap()
		if !addr.IsGlobalUnicast() && !addr.IsLinkLocalUnicast() {
			continue
		}
		if !found || cost < best {
			out, best, found = out[:0], cost, true
		}
		if cost == best && !slices.Contains(out, addr) {
			out = append(out, addr)
		}
	}
	return out, scan.Err()
}

// These snapshots are checked in for local tests and replaced in the image
// build only with byte-for-byte verified data from Cloudflare.
//
//go:embed cloudflare/ips-v4
var cloudflareV4 string

//go:embed cloudflare/ips-v6
var cloudflareV6 string

var cloudflareNetworks = func() []netip.Prefix {
	var out []netip.Prefix
	for _, text := range []string{cloudflareV4, cloudflareV6} {
		for _, part := range strings.Fields(text) {
			out = append(out, netip.MustParsePrefix(part))
		}
	}
	return out
}()

func fromCloudflare(ip netip.Addr) bool {
	for _, prefix := range cloudflareNetworks {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func singleForwardedIP(r *http.Request, header string) (netip.Addr, bool) {
	if values := r.Header.Values(header); len(values) == 1 {
		return forwardedAddr(values[0])
	}
	return netip.Addr{}, false
}

func forwardedAddr(value string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	return ip.Unmap(), err == nil && ip.Zone() == ""
}

func (s *server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "unknown"
	}
	ip = ip.Unmap().WithZone("")
	prefixes, snap := s.settings().trusted, s.autoProxies.Load()
	trusted := func(ip netip.Addr) bool {
		if ip.IsLoopback() || (snap != nil && slices.Contains(snap.gateways, ip)) {
			return true
		}
		for _, p := range prefixes {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	cf := fromCloudflare(ip)
	if !cf && !trusted(ip) {
		return ip.String()
	}
	xff := r.Header.Values("X-Forwarded-For")
	if cf {
		if addr, ok := singleForwardedIP(r, "CF-Connecting-IP"); ok {
			return addr.String()
		}
	}
	if len(xff) == 0 {
		// A direct Cloudflare peer without its source header does not vouch
		// for the client-provided X-Real-IP fallback.
		if !cf {
			if addr, ok := singleForwardedIP(r, "X-Real-IP"); ok {
				return addr.String()
			}
		}
		return ip.String()
	}
	chain := strings.Split(strings.Join(xff, ","), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		next, ok := forwardedAddr(chain[i])
		if !ok {
			return ip.String()
		}
		ip = next
		if fromCloudflare(ip) {
			if addr, ok := singleForwardedIP(r, "CF-Connecting-IP"); ok {
				return addr.String()
			}
			continue
		}
		if !trusted(ip) {
			break
		}
	}
	return ip.String()
}
