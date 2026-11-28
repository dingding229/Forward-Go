package web

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestEmbeddedDist(t *testing.T) {
	disk := os.DirFS("dist")
	bundle, err := fs.Sub(embedded, "dist")
	if err != nil {
		t.Fatal(err)
	}
	// Walk the input directory independently: walking only the embedded FS
	// cannot detect build artifacts the embed directive silently excluded.
	want := distFiles(t, disk)
	got := distFiles(t, bundle)
	for name := range want {
		if !got[name] {
			t.Errorf("missing from embed: %s", name)
		}
	}
	handler := Handler()
	gzipCount := 0
	for name := range got {
		if !want[name] {
			t.Errorf("unexpected file in embed: %s", name)
			continue
		}
		wantBytes, err := fs.ReadFile(disk, name)
		if err != nil {
			t.Fatal(err)
		}
		// Gzip sidecars are private, served at the original URL only when
		// negotiated. Everything else is tested without Accept-Encoding.
		resource, gzip := strings.CutSuffix(name, ".gz")
		uri := (&url.URL{Path: "/" + resource}).EscapedPath()
		r := httptest.NewRequest(http.MethodGet, uri, nil)
		if gzip {
			gzipCount++
			r.Header.Set("Accept-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		encoding := ""
		if gzip {
			encoding = "gzip"
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != encoding || !bytes.Equal(w.Body.Bytes(), wantBytes) {
			t.Errorf("%s via %s: HTTP %d, Content-Encoding=%q, bytes=%d (want 200, %q, and identical contents of %d bytes)",
				name, uri, w.Code, w.Header().Get("Content-Encoding"), w.Body.Len(), encoding, len(wantBytes))
		}
	}
	t.Logf("dist=%d embedded=%d HTTP checked=%d (%d gzip sidecars)", len(want), len(got), len(got), gzipCount)
}

func distFiles(t *testing.T, source fs.FS) map[string]bool {
	t.Helper()
	files := make(map[string]bool)
	if err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files[name] = true
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}
