package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const publicAgent = "/usr/local/bin/fwd-agent"
const managedProgramDir = defaultData + "/bin"
const managedAgent = managedProgramDir + "/fwd-agent"
const managedCore = managedProgramDir + "/fwd-core"

const coreAccount = "fwd-core"
const accountMarker = "/etc/fwd-agent/core-user.created"
const hardeningDir = "/etc/systemd/system/fwd-agent.service.d"
const hardeningFile = hardeningDir + "/50-forward-go-hardening.conf"

func managedService(cgroup string) bool {
	return strings.Contains(cgroup, "/"+agentService+"\n")
}

func noNewPrivileges() bool {
	value, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	return err == nil && value == 1
}

type coreIdentity struct{ uid, gid uint32 }

func lookupCoreUser() (coreIdentity, error) {
	u, err := user.Lookup(coreAccount)
	if err != nil {
		return coreIdentity{}, err
	}
	uid, uerr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(u.Gid, 10, 32)
	if uerr != nil || gerr != nil || uid == 0 || gid == 0 {
		return coreIdentity{}, errors.New("fwd-core 系统账号不能使用 UID/GID 0")
	}
	// Fail closed for a name collision; do not reassign an interactive user.
	passwd, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return coreIdentity{}, err
	}
	for _, line := range strings.Split(string(passwd), "\n") {
		f := strings.Split(line, ":")
		if len(f) == 7 && f[0] == coreAccount && f[2] == u.Uid && f[3] == u.Gid && (filepath.Base(f[6]) == "nologin" || filepath.Base(f[6]) == "false") {
			return coreIdentity{uint32(uid), uint32(gid)}, nil
		}
	}
	return coreIdentity{}, errors.New("现有 fwd-core 账号不是本地无登录系统账号")
}

func ensureCoreUser() (coreIdentity, error) {
	id, err := lookupCoreUser()
	var unknown user.UnknownUserError
	if !errors.As(err, &unknown) {
		return id, err
	}
	// systemd distributions ship shadow's useradd. Do not install packages
	// or write to account databases from the hardened service.
	cmd := exec.Command("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", coreAccount)
	if b, err := cmd.CombinedOutput(); err != nil {
		return id, fmt.Errorf("创建 fwd-core 系统账号: %w: %s", err, bytes.TrimSpace(b))
	}
	if err := os.MkdirAll(filepath.Dir(accountMarker), 0700); err != nil {
		return id, err
	}
	if err := atomicFile(accountMarker, []byte(coreAccount+"\n")); err != nil {
		return id, err
	}
	return lookupCoreUser()
}

func (id coreIdentity) apply(cmd *exec.Cmd, bind bool) {
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if id.uid == 0 { // non-root developer/test invocation
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: id.uid, Gid: id.gid}}
	if bind {
		cmd.SysProcAttr.AmbientCaps = []uintptr{unix.CAP_NET_BIND_SERVICE}
	}
}

func requireOwnedDir(path string, gid int, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	dir, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err := unix.Fchown(dir, 0, gid); err != nil {
		return err
	}
	return unix.Fchmod(dir, uint32(mode))
}

func (s coreScope) prepareDirs() error {
	if s.identity.uid == 0 {
		for _, sub := range []string{"rules", "run", "logs", "ready"} {
			if err := os.MkdirAll(filepath.Join(s.dir, sub), 0700); err != nil {
				return err
			}
		}
		return nil
	}
	for _, item := range []struct {
		sub  string
		gid  int
		mode os.FileMode
	}{
		{"", int(s.identity.gid), 0710}, {"rules", int(s.identity.gid), 0710}, {"ready", int(s.identity.gid), 0710},
		{"run", 0, 0700}, {"logs", 0, 0700}, {"update", 0, 0700},
	} {
		if err := requireOwnedDir(filepath.Join(s.dir, item.sub), item.gid, item.mode); err != nil {
			return err
		}
	}
	return nil
}

func servicePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil || path == "/" || strings.ContainsAny(path, "\r\n\x00") {
		return "", errors.New("无效的 systemd 可写路径")
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(path) + `"`, nil
}

// Move standard installs into the private state tree so the service can use
// atomic rename/rollback without a writable /usr/local/bin. Existing command
// paths remain symlinks; pre-migration workers are still recognized in /proc.
func migrateStandardPrograms(data, exe, core string) (string, string, error) {
	if data != defaultData || (exe != publicAgent && exe != managedAgent) || (core != defaultCore && core != managedCore) {
		return exe, core, nil
	}
	if err := requireOwnedDir(managedProgramDir, 0, 0755); err != nil {
		return exe, core, err
	}
	for _, pair := range [][3]string{{exe, managedAgent, publicAgent}, {core, managedCore, defaultCore}} {
		from, to, link := pair[0], pair[1], pair[2]
		if from == to {
			continue
		}
		raw, err := os.ReadFile(from)
		if err != nil {
			return exe, core, err
		}
		if err = installExecutable(to, raw); err != nil {
			return exe, core, err
		}
		f, err := os.CreateTemp(filepath.Dir(link), ".forward-go-link-")
		if err != nil {
			return exe, core, err
		}
		f.Close()
		name := f.Name()
		defer os.Remove(name)
		if err = os.Remove(name); err != nil {
			return exe, core, err
		}
		if err = os.Symlink(to, name); err != nil {
			return exe, core, err
		}
		if err = os.Rename(name, link); err != nil {
			return exe, core, err
		}
	}
	return managedAgent, managedCore, nil
}

func serviceHardening(data, executable, core string) (string, error) {
	var paths []string
	seen := map[string]bool{}
	managed := executable == managedAgent && core == managedCore && data == defaultData
	requested := []string{data}
	if !managed {
		requested = append(requested, filepath.Dir(executable), filepath.Dir(core))
	}
	for _, p := range requested {
		q, err := servicePath(p)
		if err != nil {
			return "", err
		}
		if !seen[q] {
			paths = append(paths, q)
			seen[q] = true
		}
	}
	var recovery string
	if managed {
		recovery = `StateDirectory=
ExecStartPre=
ExecStartPre=/bin/sh -c 'if [ -x /var/lib/fwd-agent/bin/fwd-agent.bak ]; then exec /var/lib/fwd-agent/bin/fwd-agent.bak --recover; fi'
`
	}
	return `[Service]
` + recovery + `CapabilityBoundingSet=CAP_CHOWN CAP_KILL CAP_SETUID CAP_SETGID CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_SYS_PTRACE
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=` + strings.Join(paths, " ") + `
ProtectHome=yes
PrivateTmp=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
LockPersonality=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
SystemCallArchitectures=native
UMask=0077
`, nil
}

// The signed installer calls this explicitly. An older, already installed
// unit calls it once from the new agent, before its filesystem is sandboxed.
func ConfigureService() (bool, error) {
	if _, err := ensureCoreUser(); err != nil {
		return false, err
	}
	data := getEnv("DATA_DIR", defaultData)
	core, err := filepath.EvalSymlinks(getEnv("CORE_BIN", defaultCore))
	if err != nil {
		return false, err
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	exe, core, err = migrateStandardPrograms(data, exe, core)
	if err != nil {
		return false, fmt.Errorf("迁移被控程序文件: %w", err)
	}
	text, err := serviceHardening(data, exe, core)
	if err != nil {
		return false, err
	}
	if existing, err := os.ReadFile(hardeningFile); err == nil && string(existing) == text {
		return false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(hardeningDir, 0755); err != nil {
		return false, err
	}
	if err := os.MkdirAll(data, 0700); err != nil {
		return false, err
	}
	if err := atomicFile(hardeningFile, []byte(text)); err != nil {
		return false, err
	}
	if _, err := systemctl("daemon-reload"); err != nil {
		_ = os.Remove(hardeningFile)
		return false, fmt.Errorf("重新加载加固配置: %w", err)
	}
	return true, nil
}
