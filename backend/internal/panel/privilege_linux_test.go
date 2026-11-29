package panel

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDataMigrationDoesNotChownOutsideDataDir(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("ownership migration requires root")
	}
	parent := t.TempDir()
	outside := filepath.Join(parent, "untouched")
	data := filepath.Join(parent, "data")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(data, "link")); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(data, "panel.db")
	if err := os.WriteFile(inside, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateOwner(data, panelID); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]uint32{data: panelID, inside: panelID, outside: 0} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st := info.Sys().(*syscall.Stat_t); st.Uid != want || st.Gid != want {
			t.Errorf("%s has %d:%d, want %d", path, st.Uid, st.Gid, want)
		}
	}
	if err := os.Link(outside, filepath.Join(data, "hard")); err != nil {
		t.Fatal(err)
	}
	if err := migrateOwner(data, panelID); err == nil {
		t.Fatal("migrated a hard-linked file outside the data dir")
	}
}
