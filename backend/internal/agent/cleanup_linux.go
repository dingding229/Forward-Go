package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const agentService = "fwd-agent.service"
const cleanupService = "fwd-agent-cleanup.service"

func systemctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	return string(out), err
}

func hasStopJob(jobs string) bool {
	for _, line := range strings.Split(jobs, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[1] == agentService && (f[2] == "stop" || f[2] == "restart") {
			return true
		}
	}
	return false
}

// ExecStopPost may run even after a crash with Restart=always. On systemd
// 252 the automatic restart job is scheduled only after ExecStopPost exits.
// A queued stop/restart job at this point is a real operator/system stop.
func serviceTerminal() (bool, error) {
	status, err := systemctl("show", "-p", "ActiveState", "--value", agentService)
	status = strings.TrimSpace(status)
	return status == "inactive" || status == "failed", err
}

func Cleanup(inactive, legacy bool) error {
	dir := getEnv("DATA_DIR", defaultData)
	bin := getEnv("CORE_BIN", defaultCore)
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	scope, err := getCoreScope(dir, bin)
	if err != nil {
		return err
	}
	if inactive {
		if terminal, err := serviceTerminal(); err != nil || !terminal {
			return err
		}
		// This unit is in the same slice as the service but cannot itself be in
		// its cgroup. Protect against a manually launched cleanup from elsewhere.
		lines := strings.Split(scope.cgroup, "\n")
		matched := false
		for i, line := range lines {
			if strings.HasSuffix(line, "/"+cleanupService) {
				lines[i] = strings.TrimSuffix(line, cleanupService) + agentService
				matched = true
			}
		}
		if !matched {
			return errors.New("清理服务不在预期的 cgroup")
		}
		scope.cgroup = strings.Join(lines, "\n")
	} else {
		// systemd may place the control process below the service's cgroup.
		scope.cgroup = strings.ReplaceAll(scope.cgroup, "/"+agentService+"/control\n", "/"+agentService+"\n")
		if legacy {
			if !strings.Contains(scope.cgroup, "/"+agentService+"\n") {
				return errors.New("清理进程不在预期的 cgroup")
			}
		} else {
			jobs, err := systemctl("list-jobs", "--full", "--plain", "--no-legend", "--no-pager")
			if err != nil {
				return fmt.Errorf("查询 systemd 停止任务: %w", err)
			}
			if !hasStopJob(jobs) {
				return nil
			}
		}
	}
	lock, err := os.OpenFile(filepath.Join(scope.dir, ".agent.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if inactive && errors.Is(err, unix.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	if inactive {
		// OnSuccess/OnFailure also observes restarts. Do not clean while the
		// service is activating, including while its restart timer is pending.
		if terminal, err := serviceTerminal(); err != nil || !terminal {
			return err
		}
	}
	slog.Debug("systemd 停止后清理", "result", os.Getenv("SERVICE_RESULT"), "exit_code", os.Getenv("EXIT_CODE"))
	stopErr := scope.stopAll()
	var collectErr error
	if legacy {
		// In mixed mode systemd cannot preserve the data plane. Clean up before
		// the restart delay, so cancelling the scheduled restart leaves no table.
		a := agent{dir: scope.dir}
		if a.hasTable, collectErr = tableExists(); collectErr == nil && a.hasTable {
			raw, err := os.ReadFile(filepath.Join(scope.dir, "state.json"))
			if err == nil && json.Unmarshal(raw, &a.state) == nil {
				collectErr = a.collect()
			}
		}
	}
	return errors.Join(stopErr, collectErr, deleteTable())
}
