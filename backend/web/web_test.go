package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func zipped(data string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(data))
	_ = w.Close()
	return b.Bytes()
}

func TestStaticHandler(t *testing.T) {
	const html = "<!doctype html><title>Forward-Go</title>"
	const js = "console.log('forward-go')"
	h := staticHandler(fstest.MapFS{
		"index.html":                {Data: []byte(html)},
		"index.html.gz":             {Data: zipped(html)},
		"assets/app-ZnBI1_f0.js":    {Data: []byte(js)},
		"assets/app-ZnBI1_f0.js.gz": {Data: zipped(js)},
		"assets/runtime.js":         {Data: []byte(js)},
	})
	get := func(method, path, encoding, tag, byteRange string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if encoding != "" {
			req.Header.Set("Accept-Encoding", encoding)
		}
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, path := range []string{"/", "/nodes", "/nodes/1", "/rules", "/index.html"} {
		w := get("GET", path, "", "", "")
		if w.Code != http.StatusOK || w.Body.String() != html || w.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d %v %s", path, w.Code, w.Header(), w.Body)
		}
	}
	for _, path := range []string{"/assets", "/assets/unknown", "/missing.css", "/assets/app-ZnBI1_f0.js.gz"} {
		if w := get("GET", path, "gzip", "", ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", path, w.Code)
		}
	}
	if w := get("GET", "/assets/runtime.js", "gzip", "", ""); w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("non-fingerprinted asset: %v", w.Header())
	}
	const asset = "/assets/app-ZnBI1_f0.js"
	i := get("GET", asset, "gzip;q=0, *;q=1", "", "")
	g := get("GET", asset, "br, gzip", "", "")
	if i.Code != 200 || i.Header().Get("Content-Encoding") != "" || i.Body.String() != js {
		t.Fatalf("identity: %d %v %s", i.Code, i.Header(), i.Body)
	}
	if g.Code != 200 || g.Header().Get("Content-Encoding") != "gzip" || g.Header().Get("Content-Type") != i.Header().Get("Content-Type") {
		t.Fatalf("gzip: %d %v", g.Code, g.Header())
	}
	for _, w := range []*httptest.ResponseRecorder{i, g} {
		if w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("cache headers: %v", w.Header())
		}
	}
	z, err := gzip.NewReader(g.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if raw, err := io.ReadAll(z); err != nil || string(raw) != js {
		t.Fatalf("gzip payload: %s %v", raw, err)
	}
	gTag, iTag := g.Header().Get("ETag"), i.Header().Get("ETag")
	if gTag == "" || iTag == "" || gTag == iTag {
		t.Fatalf("variant ETags: gzip %q, identity %q", gTag, iTag)
	}
	if w := get("GET", asset, "gzip", gTag, ""); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("gzip revalidation: %d %v", w.Code, w.Header())
	}
	if w := get("GET", asset, "gzip", iTag, ""); w.Code != 200 {
		t.Errorf("wrong variant tag: %d", w.Code)
	}
	if w := get("HEAD", asset, "gzip", "", ""); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != g.Header().Get("Content-Length") {
		t.Errorf("HEAD: %d %v", w.Code, w.Header())
	}
	if w := get("GET", asset, "gzip", "", "bytes=0-6"); w.Code != 206 || w.Body.String() != js[:7] || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("range: %d %v %s", w.Code, w.Header(), w.Body)
	}
}
