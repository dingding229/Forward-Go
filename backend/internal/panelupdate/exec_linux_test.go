//go:build linux

package panelupdate

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"testing"
	"time"
)

func TestSealedLinuxExecutable(t *testing.T) {
	dir := t.TempDir()
	if err := CheckExecutableMount(dir); err != nil {
		t.Fatal(err)
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd, fd, err := command(ctx, program, "-test.run=^$")
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	if _, err := fd.WriteAt([]byte("tamper"), 0); !errors.Is(err, unix.EPERM) {
		t.Fatalf("program snapshot unexpectedly writable: %v", err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sealed exec: %v: %s", err, out)
	}
}
