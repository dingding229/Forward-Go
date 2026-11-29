package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"forward-go/internal/panel"
	"forward-go/internal/panelupdate"
	"forward-go/internal/seal"
	"golang.org/x/term"
)

var version = "0.0.0-dev"
var agentVersion = "0.0.0-dev"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, panelupdate.ErrRestart) {
			os.Exit(panelupdate.RestartExit)
		}
		slog.Error("[Forward-Go] 运行失败", "error", err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 1 && args[0] == "--selftest" {
		fmt.Println(version)
		return nil
	}
	if len(args) == 2 && args[0] == "--upgrade-worker" {
		if args[1] != version || os.Geteuid() == 0 {
			return errors.New("无效的面板升级进程")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return panel.RunWorker(ctx, version, agentVersion)
	}
	if len(args) == 0 || len(args) == 1 && args[0] == "panel" {
		if err := panel.DropPrivileges(); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return panel.Run(ctx, version, agentVersion)
	}
	if len(args) == 1 && args[0] == "keygen" {
		pub, seed, err := seal.Keygen()
		if err != nil {
			return err
		}
		fmt.Printf("public_key=%s\nprivate_seed=%s\n", pub, seed)
		return nil
	}
	if args[0] != "reset-password" {
		return errors.New("用法：forward-go [panel|reset-password|keygen]")
	}
	f := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	pw := f.String("password", "", "新密码，省略则交互输入")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("不支持额外参数")
	}
	if *pw == "" {
		fmt.Fprint(os.Stderr, "新管理员密码: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		*pw = string(b)
	}
	if err := panel.DropPrivileges(); err != nil {
		return err
	}
	if err := panel.ResetPassword(*pw); err != nil {
		return err
	}
	fmt.Println("[Forward-Go] 密码已重置，旧登录已失效")
	return nil
}
