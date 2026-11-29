// Package ipgeo resolves IP metadata exclusively against bundled files.
package ipgeo

import (
	"bufio"
	"compress/gzip"
	"container/list"
	"crypto/sha256"
	_ "embed"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
	maxminddb "github.com/oschwald/maxminddb-golang/v2"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

//go:embed checksums.txt
var checksums string

const maxDataset = 64 << 20
const cacheSize = 2048

type Info struct {
	Region string `json:"region,omitempty"`
	ASN    uint32 `json:"asn,omitempty"`
	ASName string `json:"as_name,omitempty"`
}

type asnRange struct {
	first, last netip.Addr
	asn         uint32
	name        string
}

type family struct {
	region *xdb.Searcher
	asn    []asnRange
}

type cacheEntry struct {
	ip   netip.Addr
	info Info
}

type Resolver struct {
	families      [2]family
	downloadedASN *maxminddb.Reader
	// Also protects the file-backed XDB searchers' seek/read sequences.
	mu    sync.Mutex
	lru   list.List
	cache map[netip.Addr]*list.Element
}

func Open(dir string) *Resolver {
	r := &Resolver{cache: make(map[netip.Addr]*list.Element, cacheSize)}
	var failures []error
	for i, v := range []*xdb.Version{xdb.IPv4, xdb.IPv6} {
		region := fmt.Sprintf("ip2region_v%d.xdb", v.Id)
		asn := fmt.Sprintf("dbip-asn-ipv%d.csv", v.Id)
		var err error
		r.families[i].region, err = openRegion(dir, region, v)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", region, err))
		}
		r.families[i].asn, err = openASN(dir, asn, v.Bytes*8)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", asn, err))
		}
	}
	if len(failures) != 0 {
		slog.Warn("离线 IP 数据库不完整，仅显示可用的归属地和 ASN", "error", errors.Join(failures...))
	}
	return r
}

func (r *Resolver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.downloadedASN != nil {
		_ = r.downloadedASN.Close()
		r.downloadedASN = nil
	}
	for i := range r.families {
		if s := r.families[i].region; s != nil {
			s.Close()
			r.families[i].region = nil
		}
	}
}

func loadChecked(dir, name string, use func(io.Reader) error) error {
	var expected string
	for _, line := range strings.Split(checksums, "\n") {
		if cols := strings.Fields(line); len(cols) == 2 && cols[1] == name {
			expected = cols[0]
			break
		}
	}
	f, err := os.Open(filepath.Join(dir, name+".gz"))
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer z.Close()
	limited := &io.LimitedReader{R: z, N: maxDataset + 1}
	hash := sha256.New()
	if err = use(io.TeeReader(limited, hash)); err != nil {
		return err
	}
	if limited.N == 0 || expected != fmt.Sprintf("%x", hash.Sum(nil)) {
		return errors.New("文件超限或 SHA-256 校验失败")
	}
	return nil
}

func openRegion(dir, name string, v *xdb.Version) (*xdb.Searcher, error) {
	f, err := os.CreateTemp("", "forward-go-ipgeo-*")
	if err != nil {
		return nil, err
	}
	// Linux keeps the file available through its descriptor without leaving
	// unpacked data behind after the panel exits.
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	if err := loadChecked(dir, name, func(r io.Reader) error { _, err := io.Copy(f, r); return err }); err != nil {
		f.Close()
		return nil, err
	}
	vector := make([]byte, xdb.VectorIndexBytes)
	if _, err := f.ReadAt(vector, xdb.HeaderInfoLength); err != nil {
		f.Close()
		return nil, err
	}
	s, err := xdb.NewWithReader(v, f, vector, nil)
	if err != nil {
		f.Close()
	}
	return s, err
}

func openASN(dir, name string, bits int) ([]asnRange, error) {
	var spans []asnRange
	err := loadChecked(dir, name, func(r io.Reader) error {
		var err error
		spans, err = readASN(r, bits)
		return err
	})
	if err != nil {
		return nil, err
	}
	return spans, nil
}

func readASN(r io.Reader, bits int) ([]asnRange, error) {
	c := csv.NewReader(bufio.NewReaderSize(r, 64<<10))
	c.FieldsPerRecord, c.ReuseRecord = 4, true
	var out []asnRange
	names := map[string]string{}
	for {
		record, err := c.Read()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		lo, e1 := netip.ParseAddr(record[0])
		hi, e2 := netip.ParseAddr(record[1])
		asn, e3 := strconv.ParseUint(record[2], 10, 32)
		if e1 != nil || e2 != nil || e3 != nil || lo.BitLen() != bits || hi.BitLen() != bits || lo.Compare(hi) > 0 || len(out) > 0 && out[len(out)-1].last.Compare(lo) >= 0 {
			return nil, errors.New("ASN 地址范围无效或未按顺序排列")
		}
		if asn == 0 {
			continue
		}
		name, ok := names[record[3]]
		if !ok {
			name = strings.Clone(record[3])
			names[name] = name
		}
		out = append(out, asnRange{lo, hi, uint32(asn), name})
	}
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001:2::/48"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("3fff::/20"),
}

func localLabel(ip netip.Addr) string {
	if ip.IsLoopback() {
		return "本机"
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return "内网"
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return "内网"
		}
	}
	return ""
}

func formatRegion(raw string) string {
	fields := strings.Split(raw, "|")
	originalCountry := fields[0]
	// The pinned XDB uses country|province|city|ISP|country-code. Keep
	// upstream province/city/ISP names; use localized country names.
	if len(fields) == 5 {
		code := strings.TrimSpace(fields[4])
		if len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z' {
			fields = fields[:4]
			switch code {
			case "HK":
				fields[0] = "中国香港"
			case "MO":
				fields[0] = "中国澳门"
			case "TW":
				fields[0] = "中国台湾"
			default:
				if region, err := language.ParseRegion(code); err == nil && code != "ZZ" {
					if name := display.SimplifiedChinese.Regions().Name(region); name != "" {
						fields[0] = name
					}
				}
			}
		}
	}
	var parts []string
	for i, value := range fields {
		value = strings.TrimSpace(value)
		if value == "" || value == "0" || i > 0 && strings.EqualFold(value, originalCountry) {
			continue
		}
		if len(parts) == 0 || !strings.EqualFold(parts[len(parts)-1], value) {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, " ")
}

func (r *Resolver) Lookup(raw string) *Info {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return nil
	}
	ip = ip.Unmap()
	if label := localLabel(ip); label != "" {
		return &Info{Region: label}
	}
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.cache[ip]; e != nil {
		r.lru.MoveToFront(e)
		info := e.Value.(cacheEntry).info
		return populated(info)
	}
	i := 0
	if ip.Is6() {
		i = 1
	}
	f := r.families[i]
	var info Info
	if f.region != nil {
		if raw, err := f.region.Search(ip.AsSlice()); err == nil {
			info.Region = formatRegion(raw)
		}
	}
	if r.downloadedASN != nil {
		info.ASN, info.ASName, _ = lookupMMDB(r.downloadedASN, ip)
	} else {
		j := sort.Search(len(f.asn), func(j int) bool { return f.asn[j].last.Compare(ip) >= 0 })
		if j < len(f.asn) && f.asn[j].first.Compare(ip) <= 0 {
			info.ASN, info.ASName = f.asn[j].asn, f.asn[j].name
		}
	}
	r.cache[ip] = r.lru.PushFront(cacheEntry{ip, info})
	if r.lru.Len() > cacheSize {
		last := r.lru.Back()
		delete(r.cache, last.Value.(cacheEntry).ip)
		r.lru.Remove(last)
	}
	return populated(info)
}

func populated(info Info) *Info {
	if info == (Info{}) {
		return nil
	}
	return &info
}
