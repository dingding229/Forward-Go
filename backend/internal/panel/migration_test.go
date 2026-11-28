package panel

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateNodeColumns(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE nodes(id INTEGER PRIMARY KEY, name TEXT, remark TEXT, token TEXT, last_seen INTEGER, version TEXT, ` + "re" + `alm_version TEXT, ip TEXT, sys TEXT, created_at INTEGER); INSERT INTO nodes VALUES(1,'n','','abc',100,'previous','2.9.6','','null',100);`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n, err := scanNode(db.QueryRow(nodeSelect + ` WHERE n.id=1 GROUP BY n.id`))
	if err != nil || n.AgentVersion != "previous" || n.CoreVersion != "2.9.6" {
		t.Fatal(n, err)
	}
	if err = migrate(db); err != nil {
		t.Fatal(err)
	}
}
