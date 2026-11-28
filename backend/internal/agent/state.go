package agent

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"

	"forward-go/internal/proto"
)

type batch struct {
	Seq    int64        `json:"seq"`
	Report proto.Report `json:"report"`
}
type state struct {
	Stream            string                    `json:"stream_id"`
	Identity          string                    `json:"identity"`
	Seq               int64                     `json:"seq"`
	CoreMode          string                    `json:"core_mode,omitempty"`
	Blocked           map[int64]string          `json:"merged_blocked,omitempty"`
	Health            map[int64]targetHealthMap `json:"health,omitempty"`
	Rules             []proto.Rule              `json:"rules"`
	Pending           map[int64]proto.Traffic   `json:"pending"`
	Flight            *batch                    `json:"in_flight,omitempty"`
	Baseline          map[string]uint64         `json:"counter_baseline"`
	CounterGeneration string                    `json:"counter_generation,omitempty"`
	CounterShape      string                    `json:"counter_shape,omitempty"`
	CounterSpec       string                    `json:"counter_spec,omitempty"`
}

func (a *agent) load(identity string) error {
	b, err := os.ReadFile(filepath.Join(a.dir, "state.json"))
	if err == nil {
		if err = json.Unmarshal(b, &a.state); err != nil {
			return err
		}
		if a.state.Stream == "" || subtle.ConstantTimeCompare([]byte(a.state.Identity), []byte(identity)) != 1 {
			return errors.New("状态目录属于另一面板或节点，请使用安装命令重新绑定")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var raw [16]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return err
	}
	return a.save(state{Stream: hex.EncodeToString(raw[:]), Identity: identity, Rules: []proto.Rule{}})
}

// Write, fsync, rename within the directory, then sync the directory entry.
func atomicFile(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if n, err := f.Write(b); err != nil {
		return err
	} else if n != len(b) {
		return io.ErrShortWrite
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return d.Sync()
}
func (a *agent) save(next state) error {
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = atomicFile(filepath.Join(a.dir, "state.json"), b); err != nil {
		return err
	}
	a.state = next
	return nil
}
func (a *agent) stage(sys proto.System) (*batch, error) {
	if a.state.Flight != nil {
		return a.state.Flight, nil
	}
	next := a.state
	next.Seq++
	conns, dropped := a.conns.take()
	out := make([]proto.Traffic, 0, len(next.Pending))
	for _, v := range next.Pending {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	health, rest := healthBatch(a.state.Health)
	next.Health = rest
	next.Flight = &batch{Seq: next.Seq, Report: proto.Report{Sys: sys, Traffic: out, Conns: conns, ConnsDropped: dropped, Health: health}}
	next.Pending = nil
	if err := a.save(next); err != nil {
		a.conns.untake(conns, dropped)
		return nil, err
	}
	return next.Flight, nil
}
func (a *agent) ack(seq int64) (bool, error) {
	if a.state.Flight == nil || a.state.Flight.Seq != seq {
		return false, nil
	}
	next := a.state
	next.Flight = nil
	if err := a.save(next); err != nil {
		return false, err
	}
	return true, nil
}
func (a *agent) recordCounters(current map[string]uint64, delta map[int64]proto.Traffic, gen string) error {
	if len(delta) == 0 && gen == a.state.CounterGeneration && maps.Equal(current, a.state.Baseline) {
		return nil
	}
	next := a.state
	next.Baseline = current
	next.CounterGeneration = gen
	next.Pending = make(map[int64]proto.Traffic, len(next.Pending)+len(delta))
	maps.Copy(next.Pending, a.state.Pending)
	for id, t := range delta {
		v := next.Pending[id]
		v.ID = id
		v.Up = addBytes(v.Up, uint64(t.Up))
		v.Down = addBytes(v.Down, uint64(t.Down))
		next.Pending[id] = v
	}
	return a.save(next)
}
