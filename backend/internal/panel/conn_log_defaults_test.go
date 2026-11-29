package panel

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuleConnLogDefaultsAndEdit(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"test node"}`, 201)
	a := request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"default","listen_port":30001,"remote":"host:443"}`, 201)
	b := request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"opt out","listen_port":30002,"remote":"host:443","conn_log":false}`, 201)
	c := request(t, h, "PUT", "/api/rules/2", token, `{"name":"keep off"}`, 200)
	d := request(t, h, "PUT", "/api/rules/1", token, `{"name":"keep on"}`, 200)
	for i, tc := range []struct {
		response *httptest.ResponseRecorder
		want     bool
	}{{a, true}, {b, false}, {c, false}, {d, true}} {
		var got struct {
			ConnLog *bool `json:"conn_log"`
		}
		if err := json.Unmarshal(tc.response.Body.Bytes(), &got); err != nil || got.ConnLog == nil || *got.ConnLog != tc.want {
			t.Fatalf("case %d: expected conn_log=%t, got %s (%v)", i, tc.want, tc.response.Body, err)
		}
	}
	var value string
	if err := s.db.QueryRow(`SELECT dflt_value FROM pragma_table_info('rules') WHERE name='conn_log'`).Scan(&value); err != nil || value != "1" {
		t.Fatalf("new database column default %q: %v", value, err)
	}
}

func TestConnLogMigrationRunsOnceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", dir+"/panel.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(strings.Replace(schema, "conn_log INTEGER NOT NULL DEFAULT 1", "conn_log INTEGER NOT NULL DEFAULT 0", 1)); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if _, err = old.Exec(`INSERT INTO nodes(id,name,remark,token,created_at) VALUES(1,'n','','unit-token',0);
		INSERT INTO rules(id,node_id,name,listen_port,listen_addr,remote,extra_remotes,balance,protocol,listen_transport,remote_transport,enabled,status,created_at,updated_at)
		VALUES(1,1,'old enabled',30001,'0.0.0.0','host:443','[]','','tcp','','',1,'pending',0,0),
		      (2,1,'old disabled',30002,'0.0.0.0','host:443','[]','','tcp','','',0,'stopped',0,0);`); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, restarted bool) {
		t.Helper()
		db, err := openDB(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var first, second bool
		if err := db.QueryRow(`SELECT (SELECT conn_log FROM rules WHERE id=1),(SELECT conn_log FROM rules WHERE id=2)`).Scan(&first, &second); err != nil || first == restarted || !second {
			t.Fatalf("restarted=%t: conn_log values %t/%t: %v", restarted, first, second, err)
		}
		if !restarted {
			if _, err := db.Exec(`UPDATE rules SET conn_log=0 WHERE id=1`); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(t, false)
	check(t, true)
}

func TestRestoreBackupConnLogMissingAndExplicitValues(t *testing.T) {
	s, token := testPanel(t)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("password", "test-pass"); err != nil {
		t.Fatal(err)
	}
	file, err := form.CreateFormFile("file", "old-and-new.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte(`{"format":"forward-go-backup","version":1,"nodes":[{"id":1,"name":"node","token":"0123456789abcdef0123456789abcdef"}],"rules":[
		{"id":1,"node_id":1,"name":"old","listen_port":30001,"listen_addr":"0.0.0.0","remote":"host:443","enabled":true},
		{"id":2,"node_id":1,"name":"explicit off","listen_port":30002,"listen_addr":"0.0.0.0","remote":"host:443","protocol":"tcp","enabled":true,"conn_log":false},
		{"id":3,"node_id":1,"name":"explicit on","listen_port":30003,"listen_addr":"0.0.0.0","remote":"host:443","protocol":"tcp","enabled":true,"conn_log":true}
	]}`)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/backup/import", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("import status %d: %s", w.Code, w.Body)
	}
	got, err := s.snapshot(false)
	if err != nil || len(got.Rules) != 3 || !got.Rules[0].ConnLog || got.Rules[1].ConnLog || !got.Rules[2].ConnLog || got.Rules[0].Protocol != "tcp+udp" {
		t.Fatalf("unexpected restored rules: %+v (%v)", got.Rules, err)
	}
}
