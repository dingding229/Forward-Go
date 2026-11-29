package panel

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpgradeBackupIncludesCredentialsAndAudit(t *testing.T) {
	s, _ := testPanel(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s.autoBackup = newAutoBackup(ctx, dir, time.Now())
	if err := s.backupBeforeUpgrade(ctx, "2.4.0"); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(files) != 1 || !strings.HasPrefix(files[0].Name(), "forward-go-pre-upgrade-2.4.0-") {
		t.Fatalf("files %v: %v", files, err)
	}
	info, err := files[0].Info()
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("backup mode: %v %v", info, err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "backups", files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if c, err := admin(db); err != nil || c.name != "test" {
		t.Fatalf("missing admin: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action='auth.register'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit count %d: %v", n, err)
	}
}
