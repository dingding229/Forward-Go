package panel

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const panelID = 10001

// DropPrivileges runs before the HTTP server or SQLite open. The image starts
// as root only to migrate existing bind mounts; an explicit non-root user is
// never changed. Linux syscall.Set* applies credentials to all Go threads.
func DropPrivileges() error {
	if os.Getuid() != 0 && os.Geteuid() != 0 {
		return nil
	}
	dir, err := panelDataDir()
	if err != nil {
		return err
	}
	if err := migrateOwner(dir, panelID); err != nil {
		return fmt.Errorf("迁移 DATA_DIR 数据目录属主: %w", err)
	}
	if err := syscall.Setgroups(nil); err != nil {
		return fmt.Errorf("清除面板附加组: %w", err)
	}
	if err := syscall.Setgid(panelID); err != nil {
		return fmt.Errorf("降低面板 GID: %w", err)
	}
	if err := syscall.Setuid(panelID); err != nil {
		return fmt.Errorf("降低面板 UID: %w", err)
	}
	if os.Getuid() != panelID || os.Geteuid() != panelID || os.Getgid() != panelID || os.Getegid() != panelID {
		return errors.New("面板降权后身份不正确")
	}
	return nil
}

func migrateOwner(dir string, id int) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if dir == string(filepath.Separator) {
		return errors.New("数据目录不能是文件系统根目录")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err != nil || resolved != dir {
		return errors.New("数据目录不能经过符号链接")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	base, err := root.Stat(".")
	if err != nil {
		return err
	}
	device := base.Sys().(*syscall.Stat_t).Dev
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if path != "." && errors.Is(err, fs.ErrNotExist) {
			return nil // concurrent SQLite WAL/SHM cleanup
		}
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := root.Lstat(path)
		if path != "." && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Dev != device {
			return fmt.Errorf("数据目录中存在其它挂载点 %q", path)
		}
		if int(stat.Uid) == id && int(stat.Gid) == id {
			return nil
		}
		if !info.IsDir() && stat.Nlink != 1 {
			return fmt.Errorf("拒绝修改多重硬链接的文件 %q", path)
		}
		if err = root.Lchown(path, id, id); path != "." && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}
