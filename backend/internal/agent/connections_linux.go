package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"forward-go/internal/proto"
	"golang.org/x/sys/unix"
)

const connectionRate = 200

type listener struct {
	id    int64
	addr  netip.Addr
	proto string
}
type listeners struct {
	ports map[uint16]listener
	local map[netip.Addr]bool
}

func connectionListeners(rules []proto.Rule) *listeners {
	p := &listeners{ports: map[uint16]listener{}, local: map[netip.Addr]bool{}}
	for _, r := range rules {
		if r.ConnLog {
			if ip, err := netip.ParseAddr(r.ListenAddr); err == nil {
				p.ports[uint16(r.ListenPort)] = listener{r.ID, ip.Unmap(), r.Protocol}
			}
		}
	}
	if len(p.ports) == 0 {
		return nil
	}
	addr, _ := net.InterfaceAddrs()
	for _, a := range addr {
		if pfx, err := netip.ParsePrefix(a.String()); err == nil {
			p.local[pfx.Addr().Unmap()] = true
		}
	}
	return p
}

type flow struct {
	src, dst         netip.Addr
	srcPort, dstPort uint16
	proto            string
}

func (p *listeners) rule(f flow) int64 {
	l, ok := p.ports[f.dstPort]
	if !ok || l.proto != f.proto && l.proto != "tcp+udp" {
		return 0
	}
	if l.addr == f.dst || l.addr.IsUnspecified() && (!l.addr.Is4() || f.dst.Is4()) && (f.dst.IsLoopback() || p.local[f.dst]) {
		return l.id
	}
	return 0
}

type connCollector struct {
	active  atomic.Pointer[listeners]
	notify  chan struct{}
	mu      sync.Mutex
	queue   []proto.ConnEvent
	dropped int64
	ticks   [connectionRate]time.Time
	next    int
}

func newConnCollector() *connCollector { return &connCollector{notify: make(chan struct{}, 1)} }
func (c *connCollector) configure(rules []proto.Rule) {
	if c == nil {
		return
	}
	c.active.Store(connectionListeners(rules))
	select {
	case c.notify <- struct{}{}:
	default:
	}
}
func (c *connCollector) add(now time.Time, id int64, f flow) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.ticks[c.next]) < time.Second || len(c.queue) >= proto.MaxConnBatch {
		if c.dropped < math.MaxInt64 {
			c.dropped++
		}
		return
	}
	c.ticks[c.next] = now
	c.next = (c.next + 1) % connectionRate
	c.queue = append(c.queue, proto.ConnEvent{TS: now.Unix(), RuleID: id, Proto: f.proto, SrcIP: f.src.String(), SrcPort: f.srcPort})
}
func (c *connCollector) take() ([]proto.ConnEvent, int64) {
	if c == nil {
		return nil, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	q, n := c.queue, c.dropped
	c.queue, c.dropped = nil, 0
	return q, n
}
func (c *connCollector) pending() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queue) > 0 || c.dropped > 0
}
func (c *connCollector) untake(q []proto.ConnEvent, n int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	all := append(q, c.queue...)
	if len(all) > proto.MaxConnBatch {
		c.dropped = addBytes(c.dropped, uint64(len(all)-proto.MaxConnBatch))
		all = all[:proto.MaxConnBatch]
	}
	c.queue = all
	c.dropped = addBytes(c.dropped, uint64(n))
}

// Receive asynchronous NEW conntrack multicast events from the local kernel.
// This is not an NFQUEUE: the forwarding path never waits for this reader.
func (c *connCollector) run(ctx context.Context) {
	warned := false
	for ctx.Err() == nil {
		if c.active.Load() == nil {
			select {
			case <-ctx.Done():
				return
			case <-c.notify:
			}
			continue
		}
		err := c.listen(ctx)
		if err != nil {
			if !warned {
				slog.Warn("连接跟踪采集不可用，转发不受影响", "error", err)
				warned = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		} else {
			warned = false
		}
	}
}
func (c *connCollector) listen(ctx context.Context) error {
	if value, err := os.ReadFile("/proc/sys/net/netfilter/nf_conntrack_events"); err == nil && bytes.Equal(bytes.TrimSpace(value), []byte("0")) {
		return errors.New("当前网络命名空间已禁用连接跟踪事件")
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NETLINK_NETFILTER)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 1<<20)
	// NFNLGRP_CONNTRACK_NEW=1, encoded as bit zero in sockaddr_nl.
	if err = unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: 1}); err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	lastLoss := time.Time{}
	for ctx.Err() == nil && c.active.Load() != nil {
		_, err = unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 250)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		for i := 0; i < 128; i++ {
			n, addr, e := unix.Recvfrom(fd, buf, unix.MSG_DONTWAIT)
			switch {
			case errors.Is(e, unix.EAGAIN):
				i = 128
				continue
			case errors.Is(e, unix.EINTR):
				continue
			case errors.Is(e, unix.ENOBUFS):
				if time.Since(lastLoss) > time.Minute {
					slog.Warn("内核连接事件缓冲区溢出，丢失量未知")
					lastLoss = time.Now()
				}
				continue
			case e != nil:
				return e
			}
			sender, ok := addr.(*unix.SockaddrNetlink)
			if !ok || sender.Pid != 0 {
				continue
			}
			p := c.active.Load()
			if p == nil {
				return nil
			}
			now := time.Now()
			netlinkFrames(buf[:n], func(b []byte) {
				if f, ok := decodeFlow(b); ok {
					if id := p.rule(f); id > 0 {
						c.add(now, id, f)
					}
				}
			})
		}
	}
	return nil
}
func netlinkFrames(b []byte, fn func([]byte)) {
	for len(b) >= 16 {
		n := int(binary.NativeEndian.Uint32(b))
		if n < 16 || n > len(b) {
			return
		}
		typ := binary.NativeEndian.Uint16(b[4:])
		flags := binary.NativeEndian.Uint16(b[6:])
		if typ == 0x100 && flags&0x400 != 0 && n >= 20 {
			fn(b[20:n])
		}
		n = (n + 3) &^ 3
		if n > len(b) {
			return
		}
		b = b[n:]
	}
}
func attributes(b []byte, fn func(uint16, []byte)) {
	for len(b) >= 4 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			return
		}
		fn(binary.NativeEndian.Uint16(b[2:])&0x3fff, b[4:n])
		n = (n + 3) &^ 3
		if n > len(b) {
			return
		}
		b = b[n:]
	}
}
func decodeFlow(b []byte) (f flow, ok bool) {
	attributes(b, func(typ uint16, val []byte) {
		if typ != 1 {
			return
		}
		attributes(val, func(typ uint16, val []byte) {
			switch typ {
			case 1:
				attributes(val, func(typ uint16, v []byte) {
					if (typ == 1 || typ == 2) && len(v) == 4 || (typ == 3 || typ == 4) && len(v) == 16 {
						ip, _ := netip.AddrFromSlice(v)
						if typ == 1 || typ == 3 {
							f.src = ip.Unmap()
						} else {
							f.dst = ip.Unmap()
						}
					}
				})
			case 2:
				attributes(val, func(typ uint16, v []byte) {
					switch {
					case typ == 1 && len(v) == 1:
						if v[0] == 6 {
							f.proto = "tcp"
						}
						if v[0] == 17 {
							f.proto = "udp"
						}
					case typ == 2 && len(v) == 2:
						f.srcPort = binary.BigEndian.Uint16(v)
					case typ == 3 && len(v) == 2:
						f.dstPort = binary.BigEndian.Uint16(v)
					}
				})
			}
		})
	})
	return f, f.src.IsValid() && f.dst.IsValid() && f.proto != "" && f.srcPort > 0 && f.dstPort > 0
}
