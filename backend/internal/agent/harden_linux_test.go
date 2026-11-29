package agent

import (
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestStandardUnitWritablePathsAndRecovery(t *testing.T) {
	unit, err := serviceHardening(defaultData, managedAgent, managedCore)
	if err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{
		"NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectControlGroups=yes",
		"LockPersonality=yes", "RestrictSUIDSGID=yes", "SystemCallArchitectures=native",
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK",
		`ReadWritePaths="/var/lib/fwd-agent"`, managedAgent + ".bak --recover",
	} {
		if !strings.Contains(unit, option) {
			t.Errorf("missing %s", option)
		}
	}
	if strings.Contains(unit, "/usr/local/bin") || strings.Contains(unit, "CAP_DAC_OVERRIDE") {
		t.Fatal("default unit unnecessarily expands writes/capabilities")
	}
	if _, err := servicePath("/"); err == nil {
		t.Fatal("root cannot be writable exception")
	}
}

func TestMatchOnlyReusableBoundListener(t *testing.T) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEPORT, 1); err != nil {
		t.Fatal(err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := listenerAt(fd); ok {
		t.Fatal("unlistened socket matched")
	}
	if err := unix.Listen(fd, 2); err != nil {
		t.Fatal(err)
	}
	if key, ok := listenerAt(fd); !ok || key.address != netip.MustParseAddr("127.0.0.1") || key.protocol != unix.IPPROTO_TCP || key.port == 0 {
		t.Fatalf("incorrect reusable listener: %+v %v", key, ok)
	}
}
