package panelupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Test bytes and keys are generated locally; no release secrets are needed.
func distributionFixture(t *testing.T) (string, []ed25519.PublicKey) {
	t.Helper()
	home := t.TempDir()
	prog := filepath.Join(home, "bins")
	dist := filepath.Join(home, "dist")
	out := filepath.Join(home, "out")
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, arch := range arches {
		write(filepath.Join(prog, "linux_"+arch, executable), []byte("fixture:"+arch))
	}
	for _, name := range required {
		if strings.HasPrefix(name, "agent/") {
			write(filepath.Join(dist, strings.TrimPrefix(name, "agent/")), []byte(name))
		}
	}
	notes := filepath.Join(home, "CHANGELOG.md")
	write(notes, []byte("# signed notes"))
	write(filepath.Join(dist, notices), []byte("# license notices"))
	write(filepath.Join(home, regionLicense), []byte("# license text"))
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"2.3.0", "2.4.0", "2.5.0"} {
		if err := Publish(filepath.Join(out, v), prog, dist, notes, v, key); err != nil {
			t.Fatal(err)
		}
	}
	return out, []ed25519.PublicKey{pub}
}
func fixtureRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func stageFixture(t *testing.T, origin, root, version string, keys []ed25519.PublicKey) {
	t.Helper()
	o := filepath.Join(origin, version)
	raw := fixtureRead(t, filepath.Join(o, ManifestName))
	sig := fixtureRead(t, filepath.Join(o, SignatureName))
	a, err := VerifyManifest(keys, raw, sig, version, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, version)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Extract(fixtureRead(t, filepath.Join(o, a.Name)), a, dir); err != nil {
		t.Fatal(err)
	}
	for n, b := range map[string][]byte{ManifestName: raw, SignatureName: sig} {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0400); err != nil {
			t.Fatal(err)
		}
	}
}
func TestPanelManifestRejectsBadSignatureVersionArchAndHash(t *testing.T) {
	dir, keys := distributionFixture(t)
	p := filepath.Join(dir, "2.4.0")
	raw, sig := fixtureRead(t, filepath.Join(p, ManifestName)), fixtureRead(t, filepath.Join(p, SignatureName))
	a, err := VerifyManifest(keys, raw, sig, "2.4.0", runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw, sig      []byte
		version, arch string
	}{
		{append(bytes.Clone(raw), ' '), sig, "2.4.0", runtime.GOARCH}, {raw, []byte("broken"), "2.4.0", runtime.GOARCH},
		{raw, sig, "2.3.0", runtime.GOARCH}, {raw, sig, "2.4.0", "386"},
	} {
		if _, err := VerifyManifest(keys, tc.raw, tc.sig, tc.version, tc.arch); err == nil {
			t.Fatal("invalid manifest accepted")
		}
	}
	// A correctly signed manifest still needs to describe both architectures.
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	delete(manifest.Assets, "amd64")
	pub, key, _ := ed25519.GenerateKey(nil)
	modified, _ := json.Marshal(manifest)
	if _, err := VerifyManifest([]ed25519.PublicKey{pub}, modified, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, Message(modified)))), "2.4.0", "arm64"); err == nil {
		t.Fatal("missing architecture accepted")
	}
	b := fixtureRead(t, filepath.Join(p, a.Name))
	b[len(b)/2] ^= 1
	if err := VerifyArchive(b, a); err == nil {
		t.Fatal("incorrect bundle hash accepted")
	}
	if Newer("2.4.0", "2.4.0") || Newer("2.3.9", "2.4.0") || Newer("2.5.0-rc.1", "2.4.0") || !Newer("2.5.0", "2.4.0") {
		t.Fatal("version guard")
	}
}
func TestPanelTarRejectsUnsafeEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
		link string
	}{{"../escaped", tar.TypeReg, ""}, {"/tmp/escaped", tar.TypeReg, ""}, {executable, tar.TypeSymlink, "../elsewhere"}, {executable, tar.TypeLink, "other"}} {
		data := []byte("x")
		var raw bytes.Buffer
		z := gzip.NewWriter(&raw)
		tw := tar.NewWriter(z)
		n := int64(len(data))
		if tc.kind != tar.TypeReg {
			n = 0
		}
		if err := tw.WriteHeader(&tar.Header{Name: tc.name, Mode: 0400, Size: n, Typeflag: tc.kind, Linkname: tc.link}); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			if _, err := tw.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := Extract(raw.Bytes(), Asset{Hash: sum(raw.Bytes()), Files: map[string]Hash{tc.name: sum(data)}}, dir); err == nil {
			t.Fatalf("accepted %v", tc)
		}
		members, _ := os.ReadDir(dir)
		if len(members) != 0 {
			t.Fatal(members)
		}
	}
}
func TestImageSupervisorRevalidatesAndRollsBack(t *testing.T) {
	origin, keys := distributionFixture(t)
	for _, mode := range []string{"tampered", "symlink", "image-caught-up", "startup-timeout", "three-failures", "operator-stop"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			v, image := "2.4.0", "2.3.0"
			expected := 0
			stageFixture(t, origin, dir, v, keys)
			previous := ""
			switch mode {
			case "tampered":
				file := filepath.Join(dir, v, executable)
				if err := os.Chmod(file, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("modified"), 0500); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				file := filepath.Join(dir, v, executable)
				other := filepath.Join(dir, "second-copy")
				if err := os.Rename(file, other); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, file); err != nil {
					t.Fatal(err)
				}
			case "image-caught-up":
				image = v
			case "startup-timeout":
				expected = 2
				previous = "2.3.0"
				image = "2.2.0"
				stageFixture(t, origin, dir, previous, keys)
			case "three-failures":
				expected = 3
			case "operator-stop":
				expected = 1
			}
			if err := ChangeState(dir, func(s *State) error { *s = State{Target: v, Previous: previous}; return nil }); err != nil {
				t.Fatal(err)
			}
			calls := 0
			fallback := false
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := supervise(ctx, dir, image, keys, func(reason string) error {
				fallback = true
				if (reason == "") != (mode == "image-caught-up") {
					t.Fatalf("unexpected reason %q", reason)
				}
				return nil
			}, func(_ context.Context, _ []byte, version string, ready func(bool)) bootResult {
				calls++
				if previous != "" && version == previous {
					ready(false)
					cancel()
					return bootResult{}
				}
				if version != v {
					t.Fatal(version)
				}
				if mode == "operator-stop" {
					cancel()
					return bootResult{err: context.Canceled}
				}
				return bootResult{err: errors.New("fixture child exited"), timedOut: mode == "startup-timeout"}
			}, func(string) error { return nil })
			if err != nil || calls != expected || fallback != (previous == "" && mode != "operator-stop") {
				t.Fatalf("calls=%d fallback=%t error=%v", calls, fallback, err)
			}
			s, e := ReadState(dir)
			if mode == "operator-stop" {
				previous = v
			}
			if e != nil || s.Target != previous || s.Attempts != 0 {
				t.Fatalf("%+v %v", s, e)
			}
			if mode == "image-caught-up" {
				if _, err := os.Stat(filepath.Join(dir, v)); !os.IsNotExist(err) {
					t.Fatalf("obsolete bundle not removed: %v", err)
				}
			}
		})
	}
}
