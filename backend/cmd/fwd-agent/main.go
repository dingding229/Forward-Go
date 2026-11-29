package main

import (
	"context"
	"fmt"
	"forward-go/internal/seal"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"forward-go/internal/agent"
)

var version = "0.0.0-dev"

func main() {
	if len(os.Args) == 4 && os.Args[1] == "verify" {
		file, sig := os.Args[2], os.Args[3]
		if !verify(file, sig) {
			fmt.Fprintln(os.Stderr, "签名校验失败，已拒绝安装")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--selftest":
			fmt.Println(version)
			return
		case "--cleanup", "--cleanup-inactive", "--cleanup-legacy":
			if err := agent.Cleanup(os.Args[1] == "--cleanup-inactive", os.Args[1] == "--cleanup-legacy"); err != nil {
				slog.Error("停止后清理失败", "error", err)
				os.Exit(1)
			}
			return
		case "--configure-service":
			if _, err := agent.ConfigureService(); err != nil {
				slog.Error("配置被控服务加固失败", "error", err)
				os.Exit(1)
			}
			return
		case "--recover":
			if err := agent.Recovery(); err != nil {
				slog.Error("更新回滚检查失败", "error", err)
				os.Exit(1)
			}
			return
		default:
			os.Exit(2)
		}
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGUSR2)
	defer signal.Stop(signals)
	go func() {
		select {
		case sig := <-signals:
			if sig == syscall.SIGUSR2 {
				cancel(agent.ErrHandoff)
			} else {
				cancel(nil)
			}
		case <-ctx.Done():
		}
	}()
	if err := agent.Run(ctx, version); err != nil {
		slog.Error("fwd-agent 运行失败", "error", err)
		os.Exit(1)
	}
}

func verify(file, sig string) bool {
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 32<<20 {
		return false
	}
	st, err = os.Stat(sig)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 256 {
		return false
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	signature, err := os.ReadFile(sig)
	if err != nil {
		return false
	}
	release, encoded, err := seal.Envelope(string(signature))
	if err != nil {
		return false
	}
	keys, err := seal.Trusted()
	return err == nil && seal.Verify(keys, b, encoded, filepath.Base(file), runtime.GOARCH, release) == nil
}
