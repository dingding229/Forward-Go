package panel

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const backupClock = "20060102-150405"
const backupPrefix = "forward-go-backup-"
const backupSuffix = ".json.gz"

var backupNamePattern = regexp.MustCompile(`^forward-go-backup-[0-9]{8}-[0-9]{6}\.json\.gz$`)

func validBackupName(name string) bool {
	if !backupNamePattern.MatchString(name) {
		return false
	}
	_, err := time.Parse(backupClock, strings.TrimSuffix(strings.TrimPrefix(name, backupPrefix), backupSuffix))
	return err == nil
}

type autoBackupFile struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Created int64  `json:"created_at"`
}

// Every filename operation is relative to this already opened, no-follow
// directory. A matching name alone does not establish that a file is safe.
func openBackupDir(path string, create bool) (*os.File, error) {
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), path)
	if create {
		if err := dir.Chmod(0700); err != nil {
			dir.Close()
			return nil, err
		}
	}
	return dir, nil
}

func checkBackupFile(dir *os.File, name string) (st unix.Stat_t, err error) {
	if !validBackupName(name) {
		return st, bad("备份文件名无效")
	}
	err = unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, fs.ErrNotExist) {
		return st, missing("备份文件不存在")
	}
	if err != nil {
		return st, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return st, bad("不是可访问的普通备份文件")
	}
	return st, nil
}

func openBackupFile(dir *os.File, name string) (*os.File, error) {
	before, err := checkBackupFile(dir, name)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, missing("备份文件不存在")
	}
	if errors.Is(err, unix.ELOOP) {
		return nil, bad("不是可访问的普通备份文件")
	}
	if err != nil {
		return nil, err
	}
	var after unix.Stat_t
	if err = unix.Fstat(fd, &after); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if after.Mode&unix.S_IFMT != unix.S_IFREG || after.Nlink != 1 || after.Dev != before.Dev || after.Ino != before.Ino {
		unix.Close(fd)
		return nil, bad("备份文件已变化，请重试")
	}
	return os.NewFile(uintptr(fd), name), nil
}

func listAutoBackupFiles(dir *os.File) ([]autoBackupFile, error) {
	files := []autoBackupFile{}
	for {
		batch, err := dir.Readdirnames(64)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		for _, name := range batch {
			if !validBackupName(name) {
				continue
			}
			st, statErr := checkBackupFile(dir, name)
			if statErr != nil {
				var e *apiError
				if errors.As(statErr, &e) {
					continue
				}
				return nil, statErr
			}
			files = append(files, autoBackupFile{Name: name, Size: st.Size, Created: st.Mtim.Sec})
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].Created != files[j].Created {
			return files[i].Created > files[j].Created
		}
		return files[i].Name > files[j].Name
	})
	return files, nil
}

func removeAutoBackupFile(dir *os.File, name string) error {
	if _, err := checkBackupFile(dir, name); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return missing("备份文件不存在")
		}
		return err
	}
	return nil
}

func pruneAutoBackups(dir *os.File, keep int) error {
	files, err := listAutoBackupFiles(dir)
	if err != nil {
		return err
	}
	if len(files) <= keep {
		return nil
	}
	for _, f := range files[keep:] {
		if err := removeAutoBackupFile(dir, f.Name); err != nil {
			if e, ok := err.(*apiError); ok && e.code == 404 {
				continue
			}
			return err
		}
	}
	return dir.Sync()
}

func saveAutoBackup(ctx context.Context, dir *os.File, zone *time.Location, write func(io.Writer) error) error {
	tmp, err := randomHex(16)
	if err != nil {
		return err
	}
	tmp = ".backup-part-" + tmp
	dfd := int(dir.Fd())
	fd, err := unix.Openat(dfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	defer f.Close()
	defer unix.Unlinkat(dfd, tmp, 0)
	gz := gzip.NewWriter(f)
	if err = write(gz); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = gz.Close(); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	for attempts := 0; attempts < 5; attempts++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		name := backupPrefix + now.In(zone).Format(backupClock) + backupSuffix
		err = unix.Renameat2(dfd, tmp, dfd, name, unix.RENAME_NOREPLACE)
		if err == nil {
			return dir.Sync()
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		// Same wall-clock second (or a DST overlap). Wait without overwriting
		// an existing entry, even if it is a symbolic link.
		timer := time.NewTimer(time.Until(now.Truncate(time.Second).Add(time.Second)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return errors.New("无法分配唯一的备份时间文件名")
}

func backupResponse(w http.ResponseWriter, name string, size int64) {
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
}

type backupReader struct {
	ctx    context.Context
	source io.Reader
}

func (r backupReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(b)
}
