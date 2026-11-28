package panel

import (
	_ "embed"
	"encoding/hex"
	"forward-go/internal/seal"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

//go:embed install.sh
var installer string

var agentArchitectures = []string{"amd64", "arm64"}

func productionAgentAssets() http.Handler {
	return agentAssets(os.DirFS("/opt/agent"))
}

func agentAssets(distribution fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		if name != "/agent/install.sh" && name != "/agent/checksums.txt" &&
			name != "/agent/download/fwd-agent" && name != "/agent/download/fwd-core" {
			respondError(w, missing("被控分发路径不存在"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			respondError(w, &apiError{405, "不支持此请求方法"})
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		if name == "/agent/install.sh" {
			w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
			keys, _ := fs.ReadFile(distribution, "signing.pub")
			profile, _ := fs.ReadFile(distribution, "trust-profile")
			raw, mode := strings.Join(strings.Fields(string(keys)), ","), strings.TrimSpace(string(profile))
			if _, err := seal.ParseKeys(raw); err != nil || (mode != "edge" && mode != "official") {
				raw, mode = "", "unconfigured"
			}
			script := strings.NewReplacer("@FWD_PUBLIC_KEYS@", raw, "@FWD_TRUST_PROFILE@", mode).Replace(installer)
			http.ServeContent(w, r, "install.sh", time.Time{}, strings.NewReader(script))
			return
		}
		values, queryErr := url.ParseQuery(r.URL.RawQuery)
		arch := values.Get("arch")
		signature := values.Get("sig") == "1" && len(values["sig"]) == 1
		expected := 1
		if signature {
			expected = 2
		}
		if name != "/agent/checksums.txt" && (queryErr != nil || arch != "amd64" && arch != "arm64" || len(values) != expected || len(values["arch"]) != 1) {
			respondError(w, bad("arch 必须为 amd64 或 arm64"))
			return
		}
		manifest, err := fs.ReadFile(distribution, "checksums.txt")
		if err != nil {
			respondError(w, missing("镜像内没有被控分发文件"))
			return
		}
		if name == "/agent/checksums.txt" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			http.ServeContent(w, r, "checksums.txt", time.Time{}, strings.NewReader(string(manifest)))
			return
		}
		tool := strings.TrimPrefix(name, "/agent/download/")
		entry := arch + "/" + tool
		sum := manifestChecksum(string(manifest), entry)
		if signature {
			body, err := fs.ReadFile(distribution, entry+".sig")
			if err != nil || len(body) > 256 {
				respondError(w, missing("程序签名不存在"))
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			http.ServeContent(w, r, tool+".sig", time.Time{}, strings.NewReader(string(body)))
			return
		}
		f, err := distribution.Open(entry)
		if err != nil {
			respondError(w, missing("被控程序不存在"))
			return
		}
		defer f.Close()
		file, ok := f.(io.ReadSeeker)
		if !ok || sum == "" {
			respondError(w, &apiError{500, "被控分发文件不完整"})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+tool+`"`)
		w.Header().Set("X-Checksum-Sha256", sum)
		w.Header().Set("ETag", `"`+sum+`"`)
		http.ServeContent(w, r, tool, time.Time{}, file)
	})
}

func manifestChecksum(manifest, path string) string {
	for _, line := range strings.Split(manifest, "\n") {
		cols := strings.Fields(line)
		if (len(cols) == 2 || len(cols) == 3) && strings.TrimPrefix(cols[1], "*") == path {
			if b, err := hex.DecodeString(cols[0]); err == nil && len(b) == 32 {
				return strings.ToLower(cols[0])
			}
		}
	}
	return ""
}
