package panel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"forward-go/internal/runtimefile"
)

// A configuration JSON export is not enough for rollback: it omits accounts,
// audit logs and other SQLite state. Use the existing private backup area and
// scheduler slot, but store an independent full SQLite snapshot.
func (s *server) backupBeforeUpgrade(ctx context.Context, target string) error {
	a := s.autoBackup
	if a == nil {
		return errors.New("备份服务未启动")
	}
	a.mu.Lock()
	if a.current != nil {
		a.mu.Unlock()
		return errors.New("自动备份正在执行，请稍后重试")
	}
	done := make(chan struct{})
	a.current = done
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.current = nil; close(done); a.mu.Unlock() }()
	dir, err := openBackupDir(a.dir, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := os.CreateTemp(a.dir, ".pre-upgrade-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = s.db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return err
	}
	f, err = os.OpenFile(tmp, os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	err = f.Sync()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	suffix := filepath.Base(tmp)[len(".pre-upgrade-"):]
	final := filepath.Join(a.dir, "forward-go-pre-upgrade-"+target+"-"+time.Now().In(s.zone).Format(backupClock)+"-"+suffix+".sqlite")
	if err = os.Rename(tmp, final); err != nil {
		return err
	}
	return runtimefile.SyncDirectory(a.dir)
}
