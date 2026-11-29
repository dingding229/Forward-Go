package panel

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keep semantic assertions for the original export format using the shared writer.
func (s *server) snapshot(traffic bool) (b backup, err error) {
	var raw bytes.Buffer
	if err = s.writeSnapshot(context.Background(), &raw, traffic); err == nil {
		err = json.Unmarshal(raw.Bytes(), &b)
	}
	return
}

func TestAutoBackupSchedule(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultAutoConfig()
	cases := []struct{ origin, expected time.Time }{
		{time.Date(2026, 11, 29, 18, 59, 30, 0, time.UTC), time.Date(2026, 11, 29, 19, 0, 0, 0, time.UTC)},
		{time.Date(2026, 11, 29, 19, 0, 1, 0, time.UTC), time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)},
	}
	for _, tt := range cases {
		if got := nextAutoBackup(cfg, autoBackupResult{}, tt.origin, zone); !got.Equal(tt.expected) {
			t.Fatalf("got %v, expected %v", got, tt.expected)
		}
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Clock = "02:30"
	origin := time.Date(2026, 3, 8, 0, 0, 0, 0, ny)
	if got := nextAutoBackup(cfg, autoBackupResult{}, origin, ny); got.Day() != 8 || got.Hour() != 3 || got.Minute() != 0 {
		t.Fatalf("DST gap: %v", got)
	}
	cfg.Frequency = "interval"
	cfg.Hours = 6
	if got := nextAutoBackup(cfg, autoBackupResult{LastRun: origin.Unix()}, origin, ny); got.Sub(origin) != 6*time.Hour {
		t.Fatalf("interval affected by DST: %v", got)
	}
}

func TestAutoBackupStartupCatchup(t *testing.T) {
	cfg := defaultAutoConfig()
	now := time.Now().Truncate(time.Second)
	if !overdueAutoBackup(cfg, autoBackupResult{}, now, time.UTC) {
		t.Fatal("first boot must be eligible for catchup")
	}
	if overdueAutoBackup(cfg, autoBackupResult{LastSuccess: now.Add(-23 * time.Hour).Unix()}, now, time.UTC) {
		t.Fatal("recent success caught up")
	}
	if !overdueAutoBackup(cfg, autoBackupResult{LastSuccess: now.Add(-25 * time.Hour).Unix(), LastRun: now.Unix(), Result: "error"}, now, time.UTC) {
		t.Fatal("failure hid overdue success")
	}
	cfg.Frequency = "interval"
	cfg.Hours = 6
	if !overdueAutoBackup(cfg, autoBackupResult{LastSuccess: now.Add(-6 * time.Hour).Unix()}, now, time.UTC) {
		t.Fatal("six-hour boundary missed")
	}
	cfg.Enabled = false
	if overdueAutoBackup(cfg, autoBackupResult{}, now, time.UTC) {
		t.Fatal("disabled job caught up")
	}
}

func TestAutoBackupNamesAndRetention(t *testing.T) {
	base := t.TempDir()
	dir, err := openBackupDir(filepath.Join(base, "backups"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	for _, name := range []string{"../../x", `..\\x`, "forward-go-backup-20261129-010101.json", "forward-go-backup-20260230-010101.json.gz", "forward-go-backup-20261129-240101.json.gz", "/forward-go-backup-20261129-010101.json.gz"} {
		if validBackupName(name) {
			t.Errorf("accepted invalid name %q", name)
		}
	}
	old, mid, newest := "forward-go-backup-20261129-030001.json.gz", "forward-go-backup-20261129-030002.json.gz", "forward-go-backup-20261129-030003.json.gz"
	for i, name := range []string{old, mid, newest, "keep.txt", "forward-go-backup-20260230-010101.json.gz"} {
		p := filepath.Join(dir.Name(), name)
		if e := os.WriteFile(p, []byte("opaque"), 0600); e != nil {
			t.Fatal(e)
		}
		stamp := time.Unix(int64(i)+50, 0)
		if e := os.Chtimes(p, stamp, stamp); e != nil {
			t.Fatal(e)
		}
	}
	outside := filepath.Join(base, "external.json.gz")
	if err = os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := "forward-go-backup-20261129-030004.json.gz"
	if err = os.Symlink(outside, filepath.Join(dir.Name(), link)); err != nil {
		t.Fatal(err)
	}
	if f, e := openBackupFile(dir, link); e == nil {
		f.Close()
		t.Fatal("download accepted symlink")
	}
	if e := removeAutoBackupFile(dir, link); e == nil {
		t.Fatal("delete accepted symlink")
	}
	folder := "forward-go-backup-20261129-030005.json.gz"
	if err = os.Mkdir(filepath.Join(dir.Name(), folder), 0700); err != nil {
		t.Fatal(err)
	}
	if err = pruneAutoBackups(dir, 2); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{mid, newest, link, folder, "keep.txt", "forward-go-backup-20260230-010101.json.gz"} {
		if _, e := os.Lstat(filepath.Join(dir.Name(), name)); e != nil {
			t.Errorf("unexpected removal: %s", name)
		}
	}
	if _, e := os.Lstat(filepath.Join(dir.Name(), old)); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("oldest file not pruned")
	}
	if data, e := os.ReadFile(outside); e != nil || string(data) != "outside" {
		t.Fatal("external target changed")
	}
	if err = os.Symlink(dir.Name(), filepath.Join(base, "linkbackups")); err != nil {
		t.Fatal(err)
	}
	if f, e := openBackupDir(filepath.Join(base, "linkbackups"), true); e == nil {
		f.Close()
		t.Fatal("symlink directory accepted")
	}
}

func TestAutoBackupCancellationAndAtomicFile(t *testing.T) {
	dir, err := openBackupDir(filepath.Join(t.TempDir(), "backups"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err = saveAutoBackup(ctx, dir, time.UTC, func(w io.Writer) error {
		_, e := io.WriteString(w, "{\"half\":")
		if e != nil {
			return e
		}
		files, e := os.ReadDir(dir.Name())
		if e != nil || len(files) != 1 || validBackupName(files[0].Name()) {
			t.Fatalf("premature publication %v %v", files, e)
		}
		cancel()
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if files, e := os.ReadDir(dir.Name()); e != nil || len(files) != 0 {
		t.Fatalf("partial file survived: %v %v", files, e)
	}
	if err = saveAutoBackup(context.Background(), dir, time.UTC, func(w io.Writer) error { _, e := io.WriteString(w, `{"ok":true}`); return e }); err != nil {
		t.Fatal(err)
	}
	files, err := listAutoBackupFiles(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	f, err := openBackupFile(dir, files[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	g, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	b, err := io.ReadAll(g)
	if err != nil || string(b) != `{"ok":true}` {
		t.Fatal(string(b), err)
	}
}

func setupAutoPanel(t *testing.T) (*server, string) {
	t.Helper()
	s, token := testPanel(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.autoBackup = newAutoBackup(ctx, t.TempDir(), time.Now())
	t.Cleanup(func() { cancel(); s.autoBackup.wait() })
	return s, token
}

func TestAutoBackupDownloadRestoreAndAudit(t *testing.T) {
	s, token := setupAutoPanel(t)
	h := s.handler()
	request(t, h, "GET", "/api/backup/auto", "", "", 401)
	var initial autoBackupStatus
	w := request(t, h, "GET", "/api/backup/auto", token, "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil || initial.Config != defaultAutoConfig() || initial.Result != "never" || initial.Files == nil {
		t.Fatal(initial, err)
	}
	request(t, h, "PUT", "/api/backup/auto", token, `{"enabled":true,"frequency":"interval","interval_hours":5,"daily_time":"03:00","retention":2,"include_traffic":true}`, 400)
	request(t, h, "PUT", "/api/backup/auto", token, `{"enabled":true,"frequency":"interval","interval_hours":6,"daily_time":"03:00","retention":2,"include_traffic":true}`, 200)
	request(t, h, "POST", "/api/nodes", token, `{"name":"Unit A"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"Rule A","listen_port":30001,"remote":"127.0.0.1:80"}`, 201)
	inProgress := make(chan struct{})
	s.autoBackup.current = inProgress
	request(t, h, "POST", "/api/backup/auto/run", token, "", 409)
	s.autoBackup.current = nil
	close(inProgress)
	request(t, h, "POST", "/api/backup/auto/run", token, "", 202)
	s.autoBackup.wait()
	w = request(t, h, "GET", "/api/backup/auto", token, "", 200)
	var state autoBackupStatus
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.Result != "success" || len(state.Files) != 1 {
		t.Fatal(state, err)
	}
	name := state.Files[0].Name
	payload := func(pw string) string {
		b, _ := json.Marshal(map[string]string{"name": name, "password": pw})
		return string(b)
	}
	request(t, h, "POST", "/api/backup/auto/download", token, `{"name":"../secret","password":"test-pass"}`, 400)
	request(t, h, "POST", "/api/backup/auto/download", token, payload(""), 401)
	w = request(t, h, "POST", "/api/backup/auto/download", token, payload("test-pass"), 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Disposition"), strings.TrimSuffix(name, ".gz")+`"`) {
		t.Fatal(w.Header())
	}
	raw := append([]byte(nil), w.Body.Bytes()...)
	var source backup
	if err := json.Unmarshal(raw, &source); err != nil || source.Hourly == nil || len(source.Nodes) != 1 || len(source.Rules) != 1 {
		t.Fatal("invalid snapshot", err)
	}
	other, otherToken := testPanel(t)
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	if err := mw.WriteField("password", "test-pass"); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", "download.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/backup/import", &form)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+otherToken)
	rec := httptest.NewRecorder()
	other.handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("import status %d: %s", rec.Code, rec.Body.String())
	}
	recovered, err := other.snapshot(true)
	if err != nil || len(recovered.Nodes) != 1 || len(recovered.Rules) != 1 || recovered.Nodes[0].Token != source.Nodes[0].Token || recovered.Rules[0].Remote != source.Rules[0].Remote {
		t.Fatal("restoration mismatch", err)
	}
	request(t, h, "DELETE", "/api/backup/auto/"+name, token, "", 200)
	request(t, h, "DELETE", "/api/backup/auto/"+name, token, "", 404)
	for i := 1; i <= 5; i++ {
		want := 401
		if i == 5 {
			want = 429
		}
		request(t, h, "POST", "/api/backup/auto/download", token, payload("audit-secret-test"), want)
	}
	var good, bad, leaked int
	if err = s.db.QueryRow(`SELECT SUM(success),SUM(NOT success),SUM(INSTR(detail,?)>0 OR INSTR(detail,?)>0) FROM audit_logs WHERE action LIKE 'backup.auto.%'`, "audit-secret-test", name).Scan(&good, &bad, &leaked); err != nil || good != 4 || bad != 10 || leaked != 0 {
		t.Fatal(good, bad, leaked, err)
	}
}
