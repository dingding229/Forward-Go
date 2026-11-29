package ipgeo

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"forward-go/internal/origin"
	"forward-go/internal/runtimefile"
	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
	maxminddb "github.com/oschwald/maxminddb-golang/v2"
)

const regionKey = "ip2region"
const asnKey = "dbip_asn"
const regionAPI = "https://api.github.com/repos/lionsoul2014/ip2region/commits?path=data&per_page=1"
const regionBase = "https://raw.githubusercontent.com/lionsoul2014/ip2region/"
const asnBase = "https://download.db-ip.com/free/dbip-asn-lite-"
const asnFile = "dbip-asn.mmdb"

var regionFiles = []string{"ip2region_v4.xdb", "ip2region_v6.xdb"}
var commitSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)
var generationName = regexp.MustCompile(`^g-[a-zA-Z0-9-]{1,64}$`)

// Source is the description of the dataset actually serving lookups (not the
// metadata of a failed staging attempt).
type Source struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	License string `json:"license"`
	URL     string `json:"url"`
	Version string `json:"version"`
	Updated int64  `json:"updated_at"`
	Size    int64  `json:"size"`
	Origin  string `json:"origin"`
}

type generation struct {
	Version   string            `json:"version"`
	Published int64             `json:"published_at"`
	Checked   int64             `json:"updated_at"`
	Hashes    map[string]string `json:"sha256"`
}
type generations struct {
	Current  string `json:"current"`
	Previous string `json:"previous,omitempty"`
}
type dataset struct {
	regions [2]*xdb.Searcher
	asn     *maxminddb.Reader
	size    int64
}

func (d *dataset) close() {
	for _, x := range d.regions {
		if x != nil {
			x.Close()
		}
	}
	if d.asn != nil {
		_ = d.asn.Close()
	}
}

type Updater struct {
	Resolver  *Resolver
	root      string
	client    *http.Client
	mu        sync.RWMutex
	sources   [2]Source
	published [2]int64
	selected  [2]string
}

func OpenUpdater(image, root string) (*Updater, error) {
	u := &Updater{Resolver: Open(image), root: root, client: origin.Client(func(v *url.URL) bool {
		return slices.Contains([]string{"api.github.com", "raw.githubusercontent.com", "download.db-ip.com"}, v.Hostname())
	})}
	u.sources = [2]Source{{regionKey, "ip2region", "Apache-2.0", "https://github.com/lionsoul2014/ip2region", "2026-11-24", 0, 0, "image"},
		{asnKey, "IP to ASN Lite by DB-IP", "CC BY 4.0", "https://db-ip.com/", "2026-11", 0, 0, "image"}}
	u.published = [2]int64{time.Date(2026, 11, 24, 6, 16, 57, 0, time.UTC).Unix(), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix()}
	for i, files := range [][]string{regionFiles, {"dbip-asn-ipv4.csv", "dbip-asn-ipv6.csv"}} {
		for _, f := range files {
			if st, err := os.Stat(filepath.Join(image, f+".gz")); err == nil {
				u.sources[i].Size += st.Size()
				u.sources[i].Updated = u.published[i]
			}
		}
	}
	if err := runtimefile.Directory(root); err != nil {
		return u, err
	}
	for i := range u.sources {
		if err := runtimefile.Directory(u.dir(i)); err != nil {
			return u, err
		}
		g, err := u.readState(i)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("读取 IP 数据版本失败", "source", u.sources[i].Key, "error", err)
			}
			continue
		}
		for _, id := range []string{g.Current, g.Previous} {
			if id == "" {
				continue
			}
			dir := filepath.Join(u.dir(i), id)
			m, err := u.readGeneration(i, id)
			if err != nil {
				slog.Warn("忽略无效的 IP 数据版本", "source", u.sources[i].Key, "error", err)
				continue
			}
			if m.Published <= u.published[i] {
				break
			}
			d, err := validateDataset(i, func(name string) ([]byte, error) { return runtimefile.Read(dir, name, maxDataset) }, m.Hashes)
			if err != nil {
				slog.Warn("忽略损坏的 IP 数据版本", "source", u.sources[i].Key, "error", err)
				continue
			}
			u.activate(i, id, m, d)
			break
		}
	}
	return u, nil
}

func (u *Updater) Sources() []Source {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return slices.Clone(u.sources[:])
}
func (u *Updater) dir(i int) string { return filepath.Join(u.root, []string{regionKey, asnKey}[i]) }
func (u *Updater) readState(i int) (g generations, err error) {
	b, err := runtimefile.Read(u.dir(i), "active.json", 4096)
	if err != nil {
		return g, err
	}
	err = json.Unmarshal(b, &g)
	if err == nil && (!generationName.MatchString(g.Current) || g.Previous != "" && (!generationName.MatchString(g.Previous) || g.Previous == g.Current)) {
		err = errors.New("无效 IP 数据版本指针")
	}
	return g, err
}
func (u *Updater) readGeneration(i int, id string) (g generation, err error) {
	b, err := runtimefile.Read(u.dir(i), id+"/metadata.json", 8192)
	if err != nil {
		return g, err
	}
	if err = json.Unmarshal(b, &g); err != nil {
		return g, err
	}
	layout := "2006-01-02"
	if i == 1 {
		layout = "2006-01"
	}
	t, err := time.Parse(layout, g.Version)
	if err != nil || g.Published <= 0 || g.Published > time.Now().Add(24*time.Hour).Unix() || time.Unix(g.Published, 0).UTC().Format(layout) != t.Format(layout) || g.Checked <= 0 {
		return g, errors.New("无效 IP 数据发布日期")
	}
	return g, nil
}

func (u *Updater) activate(i int, id string, m generation, d *dataset) {
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.Resolver
	r.mu.Lock()
	defer r.mu.Unlock()
	if i == 0 {
		for j, region := range d.regions {
			if old := r.families[j].region; old != nil {
				old.Close()
			}
			r.families[j].region = region
		}
	} else {
		if r.downloadedASN != nil {
			_ = r.downloadedASN.Close()
		}
		r.downloadedASN = d.asn
	}
	clear(r.cache)
	r.lru.Init()
	u.published[i], u.selected[i] = m.Published, id
	src := &u.sources[i]
	src.Version, src.Updated, src.Size, src.Origin = m.Version, m.Checked, d.size, "downloaded"
}

// Update checks both sources independently; one unavailable source never
// rolls back a successfully validated generation of the other source.
func (u *Updater) Update(ctx context.Context) error {
	if err := runtimefile.Directory(u.root); err != nil {
		return err
	}
	return errors.Join(u.updateRegion(ctx), u.updateASN(ctx))
}
func (u *Updater) updateRegion(ctx context.Context) error {
	b, err := origin.Read(ctx, u.client, regionAPI, 64<<10)
	if err != nil {
		return fmt.Errorf("ip2region: %w", err)
	}
	var items []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if json.Unmarshal(b, &items) != nil || len(items) != 1 || !commitSHA.MatchString(items[0].SHA) {
		return errors.New("ip2region: 上游版本信息无效")
	}
	date := items[0].Commit.Committer.Date.UTC()
	if date.IsZero() || date.After(time.Now().Add(24*time.Hour)) {
		return errors.New("ip2region: 上游日期无效")
	}
	if date.Unix() <= u.published[0] {
		return nil
	}
	return u.install(ctx, 0, date, date.Format("2006-01-02"), regionFiles, func(name string) ([]byte, error) {
		return origin.Read(ctx, u.client, regionBase+items[0].SHA+"/data/"+name, maxDataset)
	})
}
func (u *Updater) updateASN(ctx context.Context) error {
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if month.Unix() <= u.published[1] {
			return nil
		}
		v := month.Format("2006-01")
		b, err := origin.Read(ctx, u.client, asnBase+v+".mmdb.gz", maxDataset)
		if errors.Is(err, origin.ErrNotFound) {
			month = month.AddDate(0, -1, 0)
			continue
		}
		if err != nil {
			return fmt.Errorf("DB-IP: %w", err)
		}
		return u.install(ctx, 1, month, v, []string{asnFile}, func(string) ([]byte, error) { return unpackASN(b) })
	}
	return errors.New("DB-IP: 最近两个月的数据均不可用")
}
func unpackASN(b []byte) ([]byte, error) {
	if len(b) < 64<<10 || len(b) > maxDataset {
		return nil, errors.New("DB-IP: 压缩文件大小异常")
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	return origin.Bounded(z, maxDataset)
}
func (u *Updater) install(ctx context.Context, i int, date time.Time, version string, files []string, download func(string) ([]byte, error)) error {
	if err := runtimefile.Directory(u.dir(i)); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(u.dir(i), "g-")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	m := generation{Version: version, Published: date.Unix(), Checked: time.Now().Unix(), Hashes: map[string]string{}}
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := download(name)
		if err != nil {
			return err
		}
		m.Hashes[name] = fmt.Sprintf("%x", sha256.Sum256(b))
		if err = runtimefile.Atomic(filepath.Join(stage, name), b, 0400); err != nil {
			return err
		}
	}
	d, err := validateDataset(i, func(n string) ([]byte, error) { return runtimefile.Read(stage, n, maxDataset) }, m.Hashes)
	if err != nil {
		return err
	}
	defer func() {
		if !keep {
			d.close()
		}
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	persist := func(path string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return runtimefile.Atomic(path, raw, 0600)
	}
	if err = persist(filepath.Join(stage, "metadata.json"), m); err != nil {
		return err
	}
	id := filepath.Base(stage)
	g := generations{id, u.selected[i]}
	// A directory sync error can happen after the pointer's rename. Do not
	// delete a validated generation once the pointer may refer to it.
	keep = true
	if err = persist(filepath.Join(u.dir(i), "active.json"), g); err != nil {
		d.close()
		return err
	}
	u.activate(i, id, m, d)
	if entries, err := os.ReadDir(u.dir(i)); err == nil {
		for _, e := range entries {
			if generationName.MatchString(e.Name()) && e.Name() != g.Current && e.Name() != g.Previous {
				_ = os.RemoveAll(filepath.Join(u.dir(i), e.Name()))
			}
		}
	}
	return nil
}

func validateDataset(i int, read func(string) ([]byte, error), hashes map[string]string) (ret *dataset, err error) {
	d := &dataset{}
	defer func() {
		if recover() != nil {
			err = errors.New("IP 数据格式无效")
			ret = nil
		}
		if ret == nil {
			d.close()
		}
	}()
	get := func(name string) ([]byte, error) {
		b, err := read(name)
		if err != nil {
			return nil, err
		}
		if len(b) < 256<<10 || len(b) > maxDataset || hashes[name] != fmt.Sprintf("%x", sha256.Sum256(b)) {
			return nil, fmt.Errorf("%s: 大小或 SHA-256 校验失败", name)
		}
		d.size += int64(len(b))
		return b, nil
	}
	if i == 0 {
		for j, v := range []*xdb.Version{xdb.IPv4, xdb.IPv6} {
			b, err := get(regionFiles[j])
			if err != nil {
				return nil, err
			}
			if err = validateXDB(b, v); err != nil {
				return nil, err
			}
			d.regions[j], err = xdb.NewWithBuffer(v, b)
			if err != nil {
				return nil, err
			}
		}
		country, e := d.regions[0].Search("114.114.114.114")
		v6, e6 := d.regions[1].Search("2606:4700:4700::1111")
		if e != nil || e6 != nil || !strings.HasPrefix(formatRegion(country), "中国") || formatRegion(v6) == "" {
			return nil, errors.New("ip2region: 已知地址抽查失败")
		}
	} else {
		b, err := get(asnFile)
		if err != nil {
			return nil, err
		}
		d.asn, err = maxminddb.OpenBytes(b)
		if err != nil {
			return nil, fmt.Errorf("DB-IP 格式无效: %w", err)
		}
		if !strings.Contains(strings.ToUpper(d.asn.Metadata.DatabaseType), "ASN") || d.asn.Metadata.IPVersion != 6 || d.asn.Verify() != nil {
			return nil, errors.New("DB-IP MMDB 完整性校验失败")
		}
		for _, s := range []struct {
			ip  string
			asn uint32
		}{{"1.1.1.1", 13335}, {"8.8.8.8", 15169}} {
			asn, name, err := lookupMMDB(d.asn, netip.MustParseAddr(s.ip))
			if err != nil || asn != s.asn || name == "" {
				return nil, errors.New("DB-IP: 已知 ASN 抽查失败")
			}
		}
	}
	return d, nil
}
func lookupMMDB(r *maxminddb.Reader, ip netip.Addr) (uint32, string, error) {
	var data struct {
		ASN  uint32 `maxminddb:"autonomous_system_number"`
		Name string `maxminddb:"autonomous_system_organization"`
	}
	err := r.Lookup(ip).Decode(&data)
	return data.ASN, data.Name, err
}
func validateXDB(b []byte, v *xdb.Version) error {
	h, err := xdb.NewHeader(b)
	if err != nil {
		return err
	}
	actual, err := xdb.VersionFromHeader(h)
	sec := uint64(v.SegmentIndexSize)
	start, end := uint64(h.StartIndexPtr), uint64(h.EndIndexPtr)
	if err != nil || actual.Id != v.Id || h.IndexPolicy != xdb.VectorIndexPolicy || start < xdb.XdbBufferMinBytes || end < start || end+sec > uint64(len(b)) || (end-start)%sec != 0 {
		return errors.New("XDB 头或索引范围无效")
	}
	for i := xdb.HeaderInfoLength; i < xdb.XdbBufferMinBytes; i += xdb.VectorIndexSize {
		lo, hi := uint64(binary.LittleEndian.Uint32(b[i:])), uint64(binary.LittleEndian.Uint32(b[i+4:]))
		if lo == 0 && hi == 0 {
			continue
		}
		// The official writer uses one-past-end in the very last bucket.
		if i == xdb.XdbBufferMinBytes-xdb.VectorIndexSize && lo == end && hi == end+sec {
			continue
		}
		if lo < start || hi < lo || hi > end || (lo-start)%sec != 0 || (hi-start)%sec != 0 {
			return errors.New("XDB 向量索引越界")
		}
	}
	for i := start; i <= end; i += sec {
		base := i + uint64(v.Bytes*2)
		n, p := uint64(binary.LittleEndian.Uint16(b[base:])), uint64(binary.LittleEndian.Uint32(b[base+2:]))
		if n != 0 && (p < xdb.XdbBufferMinBytes || p+n > start) {
			return errors.New("XDB 地区数据指针越界")
		}
	}
	return nil
}
