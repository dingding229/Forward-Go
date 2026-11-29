package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"strings"
	"testing"
	"time"

	"forward-go/internal/proto"
)

func TestUpgradeRollback(t *testing.T) {
	dir := t.TempDir()
	p := updateFiles{dir, filepath.Join(dir, "agent"), filepath.Join(dir, "core")}
	for _, name := range []string{p.core, p.agent} {
		if err := os.WriteFile(name, []byte("old"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.apply(stagedUpdate{job: proto.Upgrade{Version: "test"}, agent: []byte("new"), core: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 4; i++ {
		if err := p.recover(now.Add(time.Duration(i) * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{p.core, p.agent} {
		b, err := os.ReadFile(name)
		if err != nil || string(b) != "old" {
			t.Fatal(string(b), err)
		}
	}
	m, err := p.read()
	if err != nil || m.Phase != "failed" {
		t.Fatal(m, err)
	}
}
func TestUpdateOrigin(t *testing.T) {
	base, _ := url.Parse("https://panel.example.com/prefix")
	for _, raw := range []string{"//evil.example/agent/download/fwd-agent?arch=amd64", "http://panel.example.com/prefix/agent/download/fwd-agent?arch=amd64", "https://panel.example.com/prefix/../agent/download/fwd-agent?arch=amd64", "/agent/download/fwd-agent?arch=arm64"} {
		if _, err := updateURL(base, raw, "fwd-agent", "amd64"); err == nil {
			t.Fatal(raw)
		}
	}
	if u, err := updateURL(base, "/agent/download/fwd-agent?arch=amd64", "fwd-agent", "amd64"); err != nil || u.String() != "https://panel.example.com/prefix/agent/download/fwd-agent?arch=amd64" {
		t.Fatal(u, err)
	}
}

func TestUpdateChecksumAndRedirect(t *testing.T) {
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("update followed a redirect")
		w.WriteHeader(200)
	}))
	defer dest.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, dest.URL, 302)
			return
		}
		_, _ = w.Write([]byte("example"))
	}))
	defer src.Close()
	base, _ := url.Parse(src.URL)
	good := fmt.Sprintf("%x", sha256.Sum256([]byte("example")))
	if _, err := fetchUpdate(context.Background(), base, base, good); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchUpdate(context.Background(), base, base, strings.Repeat("0", 64)); err == nil {
		t.Fatal("invalid checksum accepted")
	}
	redirected, _ := url.Parse(src.URL + "/redirect")
	if _, err := fetchUpdate(context.Background(), base, redirected, good); err == nil {
		t.Fatal("redirect accepted")
	}
}

func TestStageUpgradeRejectsNonFormalEqualOrOlderBeforeDownload(t *testing.T) {
	p := updateFiles{dir: filepath.Join(t.TempDir(), "update")}
	for _, v := range []string{"2.2.2", "2.2.2+rebuilt", "2.2.1", "0.0.0-dev", "99.0.0-dev"} {
		u := proto.Upgrade{Version: v, CoreSHA: strings.Repeat("a", 64), URLs: map[string]proto.DownloadURLs{runtime.GOARCH: {}}}
		result := stageUpdate(t.Context(), p, "http://127.0.0.1", "2.2.2", u)
		if result.err == nil || result.err.Error() != "拒绝非正式版本、降级或重复版本更新" {
			t.Fatalf("version %s: %v", v, result.err)
		}
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("rejected upgrade touched staging directory: %v", err)
	}
}
