//go:build !linux

package panelupdate

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

var errUnsupported = errors.New("在线升级仅支持 Linux 容器；请使用镜像升级")

func CheckExecutableMount(string) error { return errUnsupported }
func command(context.Context, []byte, ...string) (*exec.Cmd, *os.File, error) {
	return nil, nil, errUnsupported
}
func SelfTest(context.Context, []byte, string) error { return errUnsupported }
