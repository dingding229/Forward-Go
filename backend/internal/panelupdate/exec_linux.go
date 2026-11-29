//go:build linux

package panelupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

func CheckExecutableMount(dir string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return err
	}
	if st.Flags&unix.ST_NOEXEC != 0 {
		return errors.New("数据目录挂载为 noexec，不能在线升级；请拉取新镜像")
	}
	return nil
}

// Exec from a sealed byte snapshot, not from the mutable data mount path.
// Opening a path or an ordinary fd after checking its digest alone is racy.
func command(ctx context.Context, program []byte, args ...string) (*exec.Cmd, *os.File, error) {
	fd, err := unix.MemfdCreate("forward-go-verified", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, nil, fmt.Errorf("无法建立可执行的密封程序快照: %w", err)
	}
	f := os.NewFile(uintptr(fd), "verified-forward-go")
	if _, err = f.Write(program); err == nil {
		err = f.Chmod(0500)
	}
	if err == nil {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	}
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("无法密封升级程序: %w", err)
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", args...)
	cmd.Args[0] = "forward-go"
	cmd.ExtraFiles = []*os.File{f}
	return cmd, f, nil
}

func SelfTest(ctx context.Context, program []byte, version string) error {
	cmd, f, err := command(ctx, program, "--selftest")
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("新程序无法运行（请检查挂载执行权限和 Linux 密封快照支持）: %w", err)
	}
	if strings.TrimSpace(string(out)) != version {
		return errors.New("新版面板自检版本不匹配")
	}
	return nil
}
