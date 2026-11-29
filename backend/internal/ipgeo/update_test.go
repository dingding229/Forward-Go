package ipgeo

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

// Minimal valid fixture: one segment covers each address family. The payload
// deliberately varies so that a stale LRU entry is observable after activation.
func testXDB(v *xdb.Version, region string) []byte {
	start := xdb.XdbBufferMinBytes + len(region)
	b := make([]byte, start+v.SegmentIndexSize)
	binary.LittleEndian.PutUint16(b[:], xdb.Structure30)
	binary.LittleEndian.PutUint16(b[2:], uint16(xdb.VectorIndexPolicy))
	binary.LittleEndian.PutUint32(b[8:], uint32(start))
	binary.LittleEndian.PutUint32(b[12:], uint32(start))
	binary.LittleEndian.PutUint16(b[16:], uint16(v.Id))
	binary.LittleEndian.PutUint16(b[18:], 4)
	for i := xdb.HeaderInfoLength; i < xdb.XdbBufferMinBytes; i += 8 {
		binary.LittleEndian.PutUint32(b[i:], uint32(start))
		binary.LittleEndian.PutUint32(b[i+4:], uint32(start))
	}
	copy(b[xdb.XdbBufferMinBytes:], region)
	for i := start + v.Bytes; i < start+2*v.Bytes; i++ {
		b[i] = 255
	}
	binary.LittleEndian.PutUint16(b[start+2*v.Bytes:], uint16(len(region)))
	binary.LittleEndian.PutUint32(b[start+2*v.Bytes+2:], uint32(xdb.XdbBufferMinBytes))
	return b
}
func TestIPDataInstallValidationCacheAndRestart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ipgeo")
	u, err := OpenUpdater(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Resolver.Close()
	date := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	if date.Unix() <= u.published[0]+10 {
		t.Skip("clock predates bundled data")
	}
	install := func(when time.Time, region string, corrupt string) error {
		return u.install(context.Background(), 0, when, when.Format("2006-01-02"), regionFiles, func(name string) ([]byte, error) {
			if corrupt == "size" {
				return []byte{1}, nil
			}
			v := xdb.IPv4
			if name == regionFiles[1] {
				v = xdb.IPv6
			}
			b := testXDB(v, region)
			if corrupt == "format" {
				b[0] = 0
			}
			return b, nil
		})
	}
	lookup := func(u *Updater) string {
		if r := u.Resolver.Lookup("114.114.114.114"); r != nil {
			return r.Region
		}
		return ""
	}
	if lookup(u) != "" {
		t.Fatal("unexpected initial lookup")
	} // cache negative result
	if err := install(date, "中国|第一次", ""); err != nil {
		t.Fatal(err)
	}
	if got := lookup(u); got != "中国 第一次" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ label, region, corrupt, want string }{
		{"size", "中国", "size", "大小"}, {"format", "中国", "format", "XDB"}, {"sample", "美国", "", "抽查失败"},
	} {
		if err := install(date.Add(time.Second), tc.region, tc.corrupt); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.label, err)
		}
		if got := lookup(u); got != "中国 第一次" {
			t.Fatalf("bad dataset changed live lookup: %s", got)
		}
	}
	if err := install(date.Add(2*time.Second), "中国|第二次", ""); err != nil {
		t.Fatal(err)
	}
	if got := lookup(u); got != "中国 第二次" {
		t.Fatal(got)
	}
	reopen := func(want string) {
		t.Helper()
		r, err := OpenUpdater(t.TempDir(), root)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Resolver.Close()
		if got := lookup(r); got != want || r.Sources()[0].Origin != "downloaded" {
			t.Fatalf("%s != %s, %+v", got, want, r.Sources())
		}
	}
	reopen("中国 第二次")
	g, err := u.readState(0)
	if err != nil || g.Previous == "" {
		t.Fatalf("previous not retained: %+v %v", g, err)
	}
	if err = os.Remove(filepath.Join(u.dir(0), g.Current, regionFiles[0])); err != nil {
		t.Fatal(err)
	}
	reopen("中国 第一次")
}

func TestIPDataImageWinsWhenDownloadIsOlder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ipgeo")
	u, err := OpenUpdater(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Resolver.Close()
	older := time.Unix(u.published[0]-86400, 0).UTC()
	if err := u.install(context.Background(), 0, older, older.Format("2006-01-02"), regionFiles, func(n string) ([]byte, error) {
		if n == regionFiles[0] {
			return testXDB(xdb.IPv4, "中国"), nil
		}
		return testXDB(xdb.IPv6, "中国"), nil
	}); err != nil {
		t.Fatal(err)
	}
	v, err := OpenUpdater(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Resolver.Close()
	if v.Sources()[0].Origin != "image" {
		t.Fatal(v.Sources())
	}
	if err := v.Update(canceledContext()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled update: %v", err)
	}
}
func canceledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}
