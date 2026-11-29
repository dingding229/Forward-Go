package panel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"forward-go/internal/panelupdate"
	"forward-go/internal/seal"
)

type Boot struct {
	Installed *panelupdate.Installed
	Error     string
	Ready     func() error
}

func Run(ctx context.Context, version, agentVersion string) error {
	data, err := panelDataDir()
	if err != nil {
		return err
	}
	keys, _ := seal.Trusted() // a dev binary without a trust root still serves the image version
	return panelupdate.Supervise(ctx, filepath.Join(data, "upgrade"), version, keys, func(msg string) error {
		return runPanel(ctx, version, agentVersion, Boot{Error: msg})
	})
}
func RunWorker(ctx context.Context, version, agentVersion string) error {
	r := os.NewFile(4, "upgrade-readiness")
	if r == nil {
		return errors.New("面板升级进程缺少启动确认通道")
	}
	defer r.Close()
	if exe := os.NewFile(3, "verified-executable"); exe != nil {
		exe.Close()
	}
	data, err := panelDataDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(data, "upgrade")
	state, err := panelupdate.ReadState(dir)
	if err != nil {
		return err
	}
	if state.Target != version {
		return errors.New("面板升级状态已变化")
	}
	keys, err := seal.Trusted()
	if err != nil {
		return err
	}
	bundle, err := panelupdate.Load(dir, version, runtime.GOARCH, keys)
	if err != nil {
		return err
	}
	bundle.Program = nil
	return runPanel(ctx, version, agentVersion, Boot{Installed: &bundle, Error: state.Error, Ready: func() error {
		_, err := r.Write([]byte{panelupdate.ReadyByte})
		return err
	}})
}
