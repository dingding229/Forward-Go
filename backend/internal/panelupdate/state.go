package panelupdate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"forward-go/internal/runtimefile"
	"golang.org/x/sys/unix"
)

const stateFile = "state.json"
const StartupTimeout = 90 * time.Second
const maxAttempts = 3

type State struct {
	Target   string `json:"target,omitempty"`
	Previous string `json:"previous,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	ReadyAt  int64  `json:"ready_at,omitempty"`
	Error    string `json:"error,omitempty"`
}

func ReadState(dir string) (State, error) {
	b, err := runtimefile.Read(dir, stateFile, 8192)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if json.Unmarshal(b, &s) != nil || s.Target != "" && !Stable(s.Target) || s.Previous != "" && (!Stable(s.Previous) || !Newer(s.Target, s.Previous)) || s.Attempts < 0 || s.Attempts > maxAttempts {
		return State{}, errors.New("升级状态文件无效")
	}
	return s, nil
}

func ChangeState(dir string, change func(*State) error) error {
	if err := runtimefile.Directory(dir); err != nil {
		return err
	}
	fd, err := unix.Open(filepath.Join(dir, ".lock"), unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return errors.New("升级状态锁不是普通文件")
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	s, err := ReadState(dir)
	if err != nil {
		return err
	}
	if err = change(&s); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return runtimefile.Atomic(filepath.Join(dir, stateFile), raw, 0600)
}
func StageState(dir, target, current string, fromData bool) error {
	if !Newer(target, current) {
		return errors.New("面板目标版本必须严格高于正在运行的版本")
	}
	return ChangeState(dir, func(s *State) error {
		if s.Target != "" && s.Target != current && !Newer(target, s.Target) {
			return errors.New("不能覆盖已安排的版本")
		}
		*s = State{Target: target}
		if fromData {
			s.Previous = current
		}
		return nil
	})
}

// Prune only version directories with a strict version basename, after a newer
// or equal trusted image has replaced them. Never follow directory symlinks.
func Prune(dir, image string) {
	root, err := runtimefile.OpenDirectory(dir)
	if err != nil {
		return
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && Stable(e.Name()) && !Newer(e.Name(), image) {
			_ = root.RemoveAll(e.Name())
		}
	}
}
