package agent

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type listenerKey struct {
	address        netip.Addr
	port, protocol int
}

func processUID(pid int) (uint32, error) {
	data, err := os.ReadFile(procPath(pid, "status"))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) == 5 && f[0] == "Uid:" {
			uid, err := strconv.ParseUint(f[2], 10, 32)
			return uint32(uid), err
		}
	}
	return 0, errors.New("进程缺少 UID")
}

func listenerAt(fd int) (key listenerKey, ok bool) {
	if on, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEPORT); err != nil || on != 1 {
		return key, false
	}
	var err error
	key.protocol, err = unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil {
		return key, false
	}
	switch key.protocol {
	case unix.IPPROTO_TCP:
		if listener, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN); err != nil || listener != 1 {
			return key, false
		}
	case unix.IPPROTO_UDP:
		if _, err := unix.Getpeername(fd); !errors.Is(err, unix.ENOTCONN) {
			return key, false
		}
	default:
		return key, false
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return key, false
	}
	switch sa := sa.(type) {
	case *unix.SockaddrInet4:
		key.address, key.port = netip.AddrFrom4(sa.Addr), sa.Port
	case *unix.SockaddrInet6:
		key.address, key.port = netip.AddrFrom16(sa.Addr).Unmap(), sa.Port
	default:
		return key, false
	}
	return key, key.port > 0
}

type movedListener struct {
	fd, uid int
	change  bool
}

// Change only listening sockets identified by the verified child's pidfd and
// exact desired endpoints. Linux sockfs fchown updates the UID compared by
// SO_REUSEPORT. On failure restore ownership while the old relay stays alive.
func (a *agent) moveLegacyListeners(w *worker) (finish func(bool), err error) {
	p, ok := a.scope.pin(w.spec.id, w.legacy.PID, w.legacy.Start)
	if !ok {
		return nil, errors.New("旧内核进程已变化")
	}
	defer p.close()
	if p.fd < 0 {
		return nil, errors.New("内核不支持旧监听无缝迁移")
	}
	if uid, err := processUID(p.rec.PID); err != nil || uid != 0 {
		return nil, errors.New("旧内核 UID 已变化")
	}
	members := make(map[int64]bool, len(w.spec.members))
	for _, id := range w.spec.members {
		members[id] = true
	}
	want := make(map[listenerKey]bool)
	for _, r := range a.state.Rules {
		if !members[r.ID] {
			continue
		}
		addr, err := netip.ParseAddr(r.ListenAddr)
		if err != nil {
			return nil, err
		}
		key := listenerKey{address: addr.Unmap(), port: r.ListenPort}
		if r.Protocol != "udp" {
			key.protocol = unix.IPPROTO_TCP
			want[key] = true
		}
		if r.Protocol != "tcp" {
			key.protocol = unix.IPPROTO_UDP
			want[key] = true
		}
	}
	if len(want) != w.spec.listeners || w.spec.listeners == 0 {
		return nil, errors.New("旧内核监听规则不一致")
	}
	fdDir := procPath(p.rec.PID, "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return nil, err
	}
	var moved []movedListener
	cleanup := func(commit bool) {
		for _, m := range moved {
			if !commit && m.change {
				_ = unix.Fchown(m.fd, m.uid, -1)
			}
			_ = unix.Close(m.fd)
		}
	}
	defer func() {
		if err != nil {
			cleanup(false)
		}
	}()
	for _, entry := range entries {
		name := entry.Name()
		link, _ := os.Readlink(fdDir + "/" + name)
		if !strings.HasPrefix(link, "socket:[") {
			continue
		}
		fd, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		dup, err := unix.PidfdGetfd(p.fd, fd, 0)
		if err != nil {
			if errors.Is(err, unix.EBADF) {
				continue
			} // connection closed
			return nil, fmt.Errorf("读取旧监听描述符: %w", err)
		}
		key, listener := listenerAt(dup)
		if !listener || !want[key] {
			unix.Close(dup)
			continue
		}
		var stat unix.Stat_t
		if err = unix.Fstat(dup, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFSOCK || (stat.Uid != 0 && stat.Uid != a.scope.identity.uid) {
			unix.Close(dup)
			return nil, errors.New("旧监听套接字的属主或类型异常")
		}
		m := movedListener{dup, int(stat.Uid), stat.Uid != a.scope.identity.uid}
		moved = append(moved, m)
		if m.change {
			if err = unix.Fchown(dup, int(a.scope.identity.uid), -1); err != nil {
				return nil, fmt.Errorf("迁移旧监听套接字属主: %w", err)
			}
		}
		delete(want, key)
		if len(want) == 0 {
			break
		}
	}
	if len(want) != 0 {
		return nil, errors.New("未找到全部旧内核监听套接字")
	}
	return cleanup, nil
}
