package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChangelogRange(t *testing.T) {
	s, auth := testPanel(t)
	text := `# Changes
## Unreleased
- 不应归到任何版本
## [v1.9.0] - 2026-10-01
### 修复
- earlier
## [v2.0.0] - 2026-11-29
### 新功能
- stable
### 安全
* digest verification
## [v2.0.0-rc.10] - 2026-11-25
- prerelease 10
## [v2.0.0-rc.2] - 2026-11-23
- prerelease 2
`
	var err error
	s.changelog, err = readChangelog(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	request(t, h, "GET", "/api/system/changelog", "", "", 401)
	request(t, h, "GET", "/api/system/changelog?from=oops", auth, "", 400)
	request(t, h, "GET", "/api/system/changelog?to=1.9.0&to=2.0.0", auth, "", 400)
	w := request(t, h, "GET", "/api/system/changelog?from=v2.0.0-rc.2&to=2.0.0", auth, "", 200)
	var got []changelogEntry
	if err = json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 2 || got[0].Version != "2.0.0" || got[0].Date != "2026-11-29" || got[0].Sections["安全"][0] != "digest verification" || got[1].Version != "2.0.0-rc.10" {
		t.Fatal(w.Body.String(), err)
	}
	w = request(t, h, "GET", "/api/system/changelog?from=2.0.0&to=2.0.0", auth, "", 200)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w.Body.String())
	}
}

func TestLatestReleaseAndSystemInfo(t *testing.T) {
	s, auth := testPanel(t)
	s.version = "0.2.3"
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, `{"tag_name":"v2.0.0"}`, "2.0.0"},
		{200, `{"tag_name":"2.1.0-rc.1","prerelease":true}`, ""},
		{200, `{"tag_name":"2.1.0","draft":true}`, ""},
		{200, `{"tag_name":"not-a-version"}`, ""},
		{200, `invalid json`, ""},
		{404, `{"message":"Not found"}`, ""},
		{429, `{"message":"Limited"}`, ""},
	} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("User-Agent") == "" || r.Header.Get("Accept") != "application/vnd.github+json" {
				t.Error("missing GitHub headers")
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		got := latestRelease(context.Background(), upstream.Client(), upstream.URL)
		upstream.Close()
		if got != tc.want {
			t.Errorf("got %q want %q for %s", got, tc.want, tc.body)
		}
	}
	w := request(t, s.handler(), "GET", "/api/system/info", auth, "", 200)
	if strings.Contains(w.Body.String(), "latest_version") || !strings.Contains(w.Body.String(), `"update_available":false`) {
		t.Fatal(w.Body)
	}
	v := "2.0.0"
	s.releaseInfo.value.Store(&v)
	w = request(t, s.handler(), "GET", "/api/system/info", auth, "", 200)
	if !strings.Contains(w.Body.String(), `"latest_version":"2.0.0"`) || !strings.Contains(w.Body.String(), `"update_available":true`) {
		t.Fatal(w.Body)
	}
	s.version = "2.0.0+local"
	w = request(t, s.handler(), "GET", "/api/system/info", auth, "", 200)
	if !strings.Contains(w.Body.String(), `"update_available":false`) {
		t.Fatal(w.Body)
	}
}
