package panel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/mod/semver"
)

const releaseURL = "https://api.github.com/repos/dingding229/forward-go/releases/latest"
const releaseInterval = 12 * time.Hour

var changelogHeading = regexp.MustCompile(`^##\s+(\[v?[^\]\s]+\]|v?[^\s]+)\s*(?:-|–)?\s*(\d{4}-\d{2}-\d{2})\s*$`)
var fullVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)

type changelogEntry struct {
	Version  string              `json:"version"`
	Date     string              `json:"date"`
	Sections map[string][]string `json:"sections"`
}

func releaseVersion(s string) string {
	if len(s) > 96 || !fullVersion.MatchString(s) {
		return ""
	}
	v := "v" + strings.TrimPrefix(s, "v")
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

// Read the subset shared by our hand-written changelog and git-cliff output.
// Markdown item text is returned as data, never rendered into panel HTML.
func readChangelog(r io.Reader) ([]changelogEntry, error) {
	out := []changelogEntry{}
	scan := bufio.NewScanner(io.LimitReader(r, 1<<20))
	index := -1
	section := ""
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if strings.HasPrefix(line, "## ") {
			index, section = -1, ""
			m := changelogHeading.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			v := releaseVersion(strings.Trim(m[1], "[]"))
			if _, err := time.Parse(time.DateOnly, m[2]); v == "" || err != nil {
				continue
			}
			out = append(out, changelogEntry{strings.TrimPrefix(v, "v"), m[2], map[string][]string{}})
			index = len(out) - 1
			continue
		}
		if index < 0 {
			continue
		}
		if h, ok := strings.CutPrefix(line, "### "); ok {
			section = strings.TrimSpace(h)
			continue
		}
		if len(line) > 2 && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")) {
			key := section
			if key == "" {
				key = "变更"
			}
			out[index].Sections[key] = append(out[index].Sections[key], strings.TrimSpace(line[2:]))
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b changelogEntry) int {
		return semver.Compare(releaseVersion(b.Version), releaseVersion(a.Version))
	})
	return out, nil
}

func loadChangelog() ([]changelogEntry, error) {
	for _, name := range []string{"/opt/forward-go/CHANGELOG.md", "CHANGELOG.md", "../CHANGELOG.md"} {
		f, err := os.Open(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entries, err := readChangelog(f)
		_ = f.Close()
		return entries, err
	}
	return nil, nil
}

func (s *server) systemChangelog(w http.ResponseWriter, r *http.Request) error {
	var from, to string
	for k, v := range r.URL.Query() {
		if len(v) != 1 {
			return bad("版本范围参数不能重复")
		}
		version := releaseVersion(v[0])
		if version == "" {
			return bad("版本范围须使用语义化版本")
		}
		switch k {
		case "from":
			from = version
		case "to":
			to = version
		default:
			return bad("未知版本范围参数")
		}
	}
	out := []changelogEntry{}
	for _, entry := range s.changelog {
		v := releaseVersion(entry.Version)
		if from != "" && semver.Compare(v, from) <= 0 {
			continue
		}
		if to != "" && semver.Compare(v, to) > 0 {
			continue
		}
		out = append(out, entry)
	}
	output(w, 200, out)
	return nil
}

func latestRelease(ctx context.Context, client *http.Client, address string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Forward-Go release checker")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&release) != nil || release.Draft || release.Prerelease {
		return ""
	}
	v := releaseVersion(release.Tag)
	if semver.Prerelease(v) != "" {
		return ""
	}
	return strings.TrimPrefix(v, "v")
}

type releaseCache struct{ value atomic.Pointer[string] }

func (c *releaseCache) run(ctx context.Context) {
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(releaseInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if v := latestRelease(ctx, client, releaseURL); v != "" {
			c.value.Store(&v)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) systemInfo(w http.ResponseWriter, _ *http.Request) error {
	out := struct {
		Version         string `json:"version"`
		AgentVersion    string `json:"agent_version"`
		CoreVersion     string `json:"core_version"`
		PanelURL        string `json:"panel_url"`
		LatestVersion   string `json:"latest_version,omitempty"`
		UpdateAvailable bool   `json:"update_available"`
	}{Version: s.version, AgentVersion: s.agentVersion, CoreVersion: coreReleaseVersion, PanelURL: s.settings().PanelURL}
	if latest := s.releaseInfo.value.Load(); latest != nil {
		out.LatestVersion = *latest
		if v := releaseVersion(s.version); v != "" {
			out.UpdateAvailable = semver.Compare(releaseVersion(*latest), v) > 0
		}
	}
	output(w, 200, out)
	return nil
}
