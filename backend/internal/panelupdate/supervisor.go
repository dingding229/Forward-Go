package panelupdate

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

type bootResult struct {
	err                error
	timedOut, switched bool
}
type launchFunc func(context.Context, []byte, string, func(bool)) bootResult

// Supervise remains in the image executable. The worker can only ask it to
// re-enter the verifier, not to exec a path supplied by the worker or DB.
func Supervise(ctx context.Context, dir, image string, keys []ed25519.PublicKey, runImage func(string) error) error {
	return supervise(ctx, dir, image, keys, runImage, launch, CheckExecutableMount)
}
func supervise(ctx context.Context, dir, image string, keys []ed25519.PublicKey, runImage func(string) error, run launchFunc, checkMount func(string) error) error {
	initialError := ""
	for ctx.Err() == nil {
		s, err := ReadState(dir)
		if err != nil {
			initialError = "读取升级状态失败：" + err.Error()
			slog.Warn(initialError)
		}
		if s.Target == "" || !Newer(s.Target, image) {
			if s.Target != "" && Stable(image) {
				Prune(dir, image)
				if err := ChangeState(dir, func(p *State) error {
					if p.Target == s.Target {
						*p = State{}
					}
					return nil
				}); err != nil {
					slog.Warn("清理旧升级状态失败", "error", err)
				}
			}
			if initialError == "" {
				initialError = s.Error
			}
			err := runImage(initialError)
			if errors.Is(err, ErrRestart) {
				initialError = ""
				continue
			}
			return err
		}
		reason := func(err error) string { return fmt.Sprintf("面板 %s 启动失败：%v", s.Target, err) }
		fail := func(msg string) error {
			slog.Warn(msg)
			return ChangeState(dir, func(p *State) error {
				if p.Target != s.Target {
					return nil
				}
				*p = State{Error: msg}
				if Newer(s.Previous, image) {
					p.Target = s.Previous
				}
				return nil
			})
		}
		if s.Attempts >= maxAttempts {
			initialError = reason(errors.New("连续三次启动失败，已回退"))
			if err := fail(initialError); err != nil {
				return runImage(initialError)
			}
			continue
		}
		var installed Installed
		if err = checkMount(dir); err == nil {
			installed, err = Load(dir, s.Target, runtime.GOARCH, keys)
		}
		if err != nil {
			initialError = reason(err)
			if err := fail(initialError); err != nil {
				return runImage(initialError)
			}
			continue
		}
		err = ChangeState(dir, func(p *State) error {
			if p.Target != s.Target {
				return errors.New("升级状态已变化")
			}
			p.Attempts++
			p.ReadyAt = 0
			return nil
		})
		if err != nil {
			return runImage(reason(err))
		}
		result := run(ctx, installed.Program, s.Target, func(stable bool) {
			if err := ChangeState(dir, func(p *State) error {
				if p.Target == s.Target {
					p.ReadyAt = time.Now().Unix()
					if stable {
						p.Attempts = 0
					}
				}
				return nil
			}); err != nil {
				slog.Warn("写入新版面板启动状态失败", "error", err)
			}
		})
		if ctx.Err() != nil {
			// Stopping the container is not a failed boot. Keep any earlier
			// failures but discard the attempt interrupted by this shutdown.
			if err := ChangeState(dir, func(p *State) error {
				if p.Target == s.Target && p.Attempts > 0 {
					p.Attempts--
				}
				return nil
			}); err != nil {
				slog.Warn("保存面板停止状态失败", "error", err)
			}
			return nil
		}
		if result.switched {
			if next, err := ReadState(dir); err == nil && Newer(next.Target, s.Target) {
				continue
			}
			result.err = errors.New("没有找到新的待启用版本")
		}
		if result.timedOut {
			initialError = reason(errors.New("90 秒内没有确认启动成功，已回退"))
			if err := fail(initialError); err != nil {
				return runImage(initialError)
			}
			continue
		}
		slog.Warn(reason(result.err))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
	return nil
}

func launch(ctx context.Context, program []byte, version string, ready func(bool)) bootResult {
	r, w, err := os.Pipe()
	if err != nil {
		return bootResult{err: err}
	}
	defer r.Close()
	defer w.Close()
	cmd, f, err := command(context.Background(), program, "--upgrade-worker", version)
	if err != nil {
		return bootResult{err: err}
	}
	defer f.Close()
	cmd.ExtraFiles = append(cmd.ExtraFiles, w)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err = cmd.Start(); err != nil {
		return bootResult{err: err}
	}
	w.Close()
	f.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	started := make(chan bool, 1)
	go func() { var b [1]byte; _, err := io.ReadFull(r, b[:]); started <- err == nil && b[0] == ReadyByte }()
	timer := time.NewTimer(StartupTimeout)
	defer timer.Stop()
	stop := func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	var stable <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			stop()
			return bootResult{err: ctx.Err()}
		case err := <-done:
			var ex *exec.ExitError
			if err == nil {
				err = errors.New("新版面板意外退出")
			}
			return bootResult{err: err, switched: errors.As(err, &ex) && ex.ExitCode() == RestartExit}
		case valid := <-started:
			started = nil
			if valid {
				timer.Stop()
				ready(false)
				steady := time.NewTimer(StartupTimeout)
				defer steady.Stop()
				stable = steady.C
			}
		case <-stable:
			stable = nil
			ready(true)
		case <-timer.C:
			stop()
			return bootResult{timedOut: true}
		}
	}
}
