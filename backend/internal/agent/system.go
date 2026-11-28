package agent

import (
	"os"
	"strconv"
	"strings"

	"forward-go/internal/proto"
)

type sampler struct{ total, idle uint64 }

func (s *sampler) read() (out proto.System) {
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		first, _, _ := strings.Cut(string(raw), "\n")
		f := strings.Fields(first)
		if len(f) >= 9 && f[0] == "cpu" {
			var total, idle uint64
			for i, v := range f[1:9] {
				n, _ := strconv.ParseUint(v, 10, 64)
				total += n
				if i == 3 || i == 4 {
					idle += n
				}
			}
			if prev := s.total; prev != 0 && total > prev && idle >= s.idle && idle-s.idle <= total-prev {
				out.CPU = 100 * (1 - float64(idle-s.idle)/float64(total-prev))
			}
			s.total, s.idle = total, idle
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		var free int64
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			switch f[0] {
			case "MemTotal:":
				out.MemTotal, _ = strconv.ParseInt(f[1], 10, 64)
			case "MemAvailable:":
				free, _ = strconv.ParseInt(f[1], 10, 64)
			}
		}
		out.MemTotal *= 1024
		out.MemUsed = max(0, out.MemTotal-free*1024)
	}
	out.Uptime = int64(procNumber("/proc/uptime"))
	out.Load1 = procNumber("/proc/loadavg")
	return
}
func procNumber(name string) float64 {
	b, err := os.ReadFile(name)
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return v
}

// Sum VmRSS of currently owned workers (bytes), not memory of a stale PID.
func (a *agent) sampleSystem() proto.System {
	out := a.sampler.read()
	for id := range a.workers {
		rec, err := a.scope.readRecord(id)
		if err != nil || rec.Boot != a.scope.boot {
			continue
		}
		owned, start, ok := a.scope.owns(rec.PID)
		if !ok || owned != id || start != rec.Start {
			continue
		}
		raw, err := os.ReadFile(procPath(rec.PID, "statm"))
		if err != nil {
			continue
		}
		fields := strings.Fields(string(raw))
		if len(fields) < 2 {
			continue
		}
		rss, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || rss < 0 {
			continue
		}
		if start, err := processStart(rec.PID); err != nil || start != rec.Start {
			continue
		}
		out.CoreProcs++
		out.CoreRSS += rss * int64(os.Getpagesize())
	}
	return out
}
