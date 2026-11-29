//go:build !linux

package panel

import (
	"errors"
	"os"
)

func DropPrivileges() error {
	if os.Geteuid() == 0 {
		return errors.New("请以非 root 用户运行；面板自动降权仅支持 Linux")
	}
	return nil
}
