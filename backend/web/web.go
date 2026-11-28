package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed all:dist
var embedded embed.FS

var fingerprinted = regexp.MustCompile(`-[A-Za-z0-9_-]{8,}\.[a-zA-Z0-9]+$`)

func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err)
	}
	return staticHandler(dist)
}

func staticHandler(dist fs.FS) http.Handler {
	var tags sync.Map // immutable embedded files, keyed by representation name
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if strings.HasSuffix(name, ".gz") {
			http.NotFound(w, r) // only content negotiation may select a sidecar
			return
		}
		if name == "" || !regularFile(dist, name) {
			if name == "assets" || strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			name = "index.html"
		}

		variant := name
		if regularFile(dist, name+".gz") {
			w.Header().Add("Vary", "Accept-Encoding")
			if r.Header.Get("Range") == "" && prefersGzip(r.Header.Values("Accept-Encoding")) {
				variant = name + ".gz"
			}
		}
		f, err := dist.Open(variant)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		file, ok := f.(io.ReadSeeker)
		if !ok {
			http.Error(w, "静态文件不可读取", http.StatusInternalServerError)
			return
		}
		tag, ok := tags.Load(variant)
		if !ok {
			hash := sha256.New()
			if _, err := io.Copy(hash, file); err != nil {
				http.Error(w, "静态文件不可读取", http.StatusInternalServerError)
				return
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				http.Error(w, "静态文件不可读取", http.StatusInternalServerError)
				return
			}
			tag = `"` + hex.EncodeToString(hash.Sum(nil)) + `"`
			tags.Store(variant, tag)
		}
		if variant != name {
			info, err := f.Stat()
			if err != nil {
				http.Error(w, "静态文件不可读取", http.StatusInternalServerError)
				return
			}
			kind := mime.TypeByExtension(path.Ext(name))
			if kind == "" {
				kind = "application/octet-stream"
			}
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		}
		cache := "no-cache"
		if strings.HasPrefix(name, "assets/") && fingerprinted.MatchString(path.Base(name)) {
			cache = "public, max-age=31536000, immutable"
		}
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("ETag", tag.(string))
		http.ServeContent(w, r, name, time.Time{}, file)
	})
}

func regularFile(dist fs.FS, name string) bool {
	info, err := fs.Stat(dist, name)
	return err == nil && info.Mode().IsRegular()
}

func prefersGzip(headers []string) bool {
	weights := make(map[string]float64, 3)
	for _, h := range headers {
		for _, item := range strings.Split(h, ",") {
			coding, rest, _ := strings.Cut(item, ";")
			coding = strings.ToLower(strings.TrimSpace(coding))
			if coding != "gzip" && coding != "*" && coding != "identity" {
				continue
			}
			q := 1.0
			for _, param := range strings.Split(rest, ";") {
				key, value, found := strings.Cut(strings.TrimSpace(param), "=")
				if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil || !(v >= 0 && v <= 1) {
					v = 0
				}
				q = v
			}
			weights[coding] = q
		}
	}
	q, explicit := weights["gzip"]
	if !explicit {
		q = weights["*"]
	}
	return q > 0 && q >= weights["identity"]
}
