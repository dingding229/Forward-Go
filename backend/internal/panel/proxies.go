package panel

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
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

func (s *server) updateAutoProxies(read func() ([]netip.Addr, error)) error {
	gateways, err := read()
	if err != nil {
		gateways = nil // a failed refresh must not leave stale addresses trusted
	}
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
	return err
}

func (s *server) refreshAutoProxies(ctx context.Context, failed bool) {
	ticker := time.NewTicker(proxyRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := s.updateAutoProxies(readDefaultGateways)
			if err != nil && !failed {
				slog.Warn("无法识别默认网关，自动可信代理仅使用回环地址", "error", err)
			}
			failed = err != nil
		}
	}
}

func readDefaultGateways() ([]netip.Addr, error) {
	var out []netip.Addr
	for _, route := range []struct {
		path string
		v6   bool
	}{{"/proc/net/route", false}, {"/proc/net/ipv6_route", true}} {
		f, err := os.Open(route.path)
		if err != nil {
			return nil, err
		}
		next, err := parseDefaultGateways(f, route.v6)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", route.path, err)
		}
		out = append(out, next...)
	}
	return out, nil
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
	if !trusted(ip) {
		return ip.String()
	}
	xff := r.Header.Values("X-Forwarded-For")
	if len(xff) == 0 {
		if real := r.Header.Values("X-Real-IP"); len(real) == 1 {
			if addr, ok := forwardedAddr(real[0]); ok {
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
		if !trusted(ip) {
			break
		}
	}
	return ip.String()
}
