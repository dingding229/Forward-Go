// Package panelupdate verifies and stages signed, complete panel distributions.
package panelupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing/fstest"

	"forward-go/internal/runtimefile"
	"forward-go/internal/seal"
	"golang.org/x/mod/semver"
)

const ManifestName = "forward-go-release.json"
const SignatureName = ManifestName + ".sig"
const MaxManifest = 64 << 10
const MaxBundle = 128 << 20
const executable = "forward-go"
const notices = "THIRD_PARTY_NOTICES.md"
const regionLicense = "licenses/ip2region.txt"

var arches = []string{"amd64", "arm64"}
var stable = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var required = func() []string {
	files := []string{executable, "CHANGELOG.md", "agent/checksums.txt", "agent/signing.pub", notices, regionLicense}
	for _, arch := range arches {
		for _, tool := range []string{"fwd-agent", "fwd-core"} {
			p := "agent/" + arch + "/" + tool
			files = append(files, p, p+".sig")
		}
	}
	return files
}()

type Hash struct {
	Size int64  `json:"size"`
	SHA  string `json:"sha256"`
}
type Asset struct {
	Name string `json:"name"`
	Hash
	Files map[string]Hash `json:"files"`
}
type Manifest struct {
	Format  int              `json:"format"`
	Version string           `json:"version"`
	Assets  map[string]Asset `json:"assets"`
}

type Installed struct {
	Program      []byte
	Distribution fstest.MapFS
	Changelog    []byte
}

func Stable(v string) bool { return len(v) <= 64 && stable.MatchString(v) && semver.IsValid("v"+v) }
func Newer(target, current string) bool {
	return Stable(target) && seal.Version(current) == current && current != "" && semver.Compare("v"+target, "v"+current) > 0
}
func PackageName(arch string) string { return "forward-go-panel-linux-" + arch + ".tar.gz" }
func Message(raw []byte) []byte {
	return append([]byte("Forward-Go panel release manifest v1\n"), raw...)
}
func sum(b []byte) Hash { return Hash{int64(len(b)), fmt.Sprintf("%x", sha256.Sum256(b))} }
func limit(name string) int64 {
	switch name {
	case executable:
		return 64 << 20
	case "CHANGELOG.md", "agent/checksums.txt", "agent/signing.pub", notices, regionLicense:
		return 1 << 20
	default:
		if filepath.Ext(name) == ".sig" {
			return 256
		}
		return 32 << 20
	}
}
func validHash(h Hash, max int64) bool {
	return h.Size > 0 && h.Size <= max && digest.MatchString(h.SHA)
}

func VerifyManifest(keys []ed25519.PublicKey, raw, sig []byte, expected, arch string) (Asset, error) {
	if len(raw) == 0 || len(raw) > MaxManifest || len(sig) > 256 {
		return Asset{}, errors.New("升级清单大小无效")
	}
	s, err := seal.Signature(string(sig))
	if err != nil {
		return Asset{}, err
	}
	valid := false
	for _, k := range keys {
		if ed25519.Verify(k, Message(raw), s) {
			valid = true
			break
		}
	}
	if !valid {
		return Asset{}, errors.New("面板升级清单签名校验失败")
	}
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF || m.Format != 1 || !Stable(m.Version) || m.Version != expected || len(m.Assets) != len(arches) {
		return Asset{}, errors.New("升级清单格式或版本不匹配")
	}
	for _, a := range arches {
		v, ok := m.Assets[a]
		if !ok || v.Name != PackageName(a) || !validHash(v.Hash, MaxBundle) || len(v.Files) != len(required) {
			return Asset{}, errors.New("升级清单架构或文件列表无效")
		}
		var total int64
		for _, p := range required {
			if h, ok := v.Files[p]; !ok || !validHash(h, limit(p)) {
				return Asset{}, errors.New("升级文件清单缺失或大小无效")
			} else {
				total += h.Size
			}
		}
		if total > MaxBundle {
			return Asset{}, errors.New("解压后升级文件超限")
		}
	}
	v, ok := m.Assets[arch]
	if !ok {
		return Asset{}, errors.New("当前架构不支持在线升级")
	}
	return v, nil
}

func PackageMessage(version, arch string, a Asset) []byte {
	return fmt.Appendf(nil, "Forward-Go panel package v1\n%s\n%s\n%s\n%d\n%s\n", version, arch, a.Name, a.Size, a.SHA)
}

func VerifyPackageSignature(keys []ed25519.PublicKey, raw []byte, version, arch string, a Asset) error {
	sig, err := seal.Signature(string(raw))
	if err != nil {
		return err
	}
	for _, key := range keys {
		if ed25519.Verify(key, PackageMessage(version, arch, a), sig) {
			return nil
		}
	}
	return errors.New("面板升级包签名校验失败")
}

func VerifyArchive(raw []byte, asset Asset) error {
	if sum(raw) != asset.Hash {
		return errors.New("面板升级包大小或 SHA-256 不匹配")
	}
	return nil
}

// Extract accepts exactly the signed regular files. The caller supplies a
// newly created private staging directory and never executes files from it.
func Extract(raw []byte, asset Asset, dir string) error {
	if err := VerifyArchive(raw, asset); err != nil {
		return err
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer z.Close()
	lr := &io.LimitedReader{R: z, N: MaxBundle + (2 << 20)}
	t := tar.NewReader(lr)
	seen := map[string]bool{}
	for {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		info, ok := asset.Files[h.Name]
		if !ok || !slices.Contains(required, h.Name) || seen[h.Name] || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Size != info.Size {
			return errors.New("升级包包含非法路径、链接或重复文件")
		}
		seen[h.Name] = true
		b, err := io.ReadAll(io.LimitReader(t, info.Size+1))
		if err != nil {
			return err
		}
		if sum(b) != info {
			return errors.New("升级包内文件的 SHA-256 不匹配")
		}
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0400)
		if h.Name == executable {
			mode = 0500
		}
		if err = runtimefile.Atomic(path, b, mode); err != nil {
			return err
		}
	}
	if len(seen) != len(asset.Files) {
		return errors.New("升级包缺少签名清单中的文件")
	}
	if _, err = io.Copy(io.Discard, lr); err != nil {
		return err
	}
	if lr.N == 0 {
		return errors.New("升级包解压大小超限")
	}
	return nil
}

// Load revalidates all persisted bytes on EVERY launch. Callers execute
// Program's immutable snapshot, and serve only the validated asset snapshot.
func Load(root, version, arch string, keys []ed25519.PublicKey) (Installed, error) {
	if !Stable(version) {
		return Installed{}, errors.New("无效升级目录版本")
	}
	raw, err := runtimefile.Read(root, version+"/"+ManifestName, MaxManifest)
	if err != nil {
		return Installed{}, err
	}
	sig, err := runtimefile.Read(root, version+"/"+SignatureName, 256)
	if err != nil {
		return Installed{}, err
	}
	a, err := VerifyManifest(keys, raw, sig, version, arch)
	if err != nil {
		return Installed{}, err
	}
	out := Installed{Distribution: fstest.MapFS{}}
	for _, name := range required {
		h := a.Files[name]
		b, err := runtimefile.Read(root, version+"/"+name, h.Size)
		if err != nil || sum(b) != h {
			return Installed{}, fmt.Errorf("升级文件校验失败: %s", name)
		}
		switch name {
		case executable:
			out.Program = b
		case "CHANGELOG.md":
			out.Changelog = b
		case notices, regionLicense:
			// Attribution is carried and verified even though it is not served.
		default:
			out.Distribution[name[len("agent/"):]] = &fstest.MapFile{Data: b, Mode: 0400}
		}
	}
	return out, nil
}

// Publish generates the two architecture tarballs and their detached, signed
// metadata using the same release key already used for agent distribution.
func Publish(outDir, binaries, dist, changelog, version string, key ed25519.PrivateKey) error {
	if !Stable(version) {
		return errors.New("面板升级包需要正式版本号")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	m := Manifest{1, version, map[string]Asset{}}
	for _, arch := range arches {
		name := PackageName(arch)
		a, err := pack(filepath.Join(outDir, name), filepath.Join(binaries, "linux_"+arch, executable), dist, changelog)
		if err != nil {
			return err
		}
		a.Name = name
		m.Assets[arch] = a
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, PackageMessage(version, arch, a))) + "\n"
		if err = os.WriteFile(filepath.Join(outDir, name+".sig"), []byte(sig), 0644); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, Message(raw))) + "\n"
	if _, err = VerifyManifest([]ed25519.PublicKey{key.Public().(ed25519.PublicKey)}, raw, []byte(sig), version, arches[0]); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(outDir, ManifestName), raw, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, SignatureName), []byte(sig), 0644)
}
func pack(path, program, dist, changelog string) (a Asset, err error) {
	a.Files = make(map[string]Hash, len(required))
	var dst bytes.Buffer
	z := gzip.NewWriter(&dst)
	t := tar.NewWriter(z)
	for _, name := range required {
		src := program
		if name == "CHANGELOG.md" {
			src = changelog
		} else if name == notices {
			src = filepath.Join(dist, notices)
		} else if name == regionLicense {
			src = filepath.Join(filepath.Dir(changelog), filepath.FromSlash(regionLicense))
		} else if name != executable {
			src = filepath.Join(dist, filepath.FromSlash(name[len("agent/"):]))
		}
		b, err := os.ReadFile(src)
		if err != nil {
			return a, err
		}
		if len(b) == 0 || int64(len(b)) > limit(name) {
			return a, fmt.Errorf("发布文件大小无效: %s", name)
		}
		a.Files[name] = sum(b)
		mode := int64(0400)
		if name == executable {
			mode = 0500
		}
		if err = t.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(b)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return a, err
		}
		if _, err = t.Write(b); err != nil {
			return a, err
		}
	}
	if err = t.Close(); err != nil {
		return a, err
	}
	if err = z.Close(); err != nil {
		return a, err
	}
	a.Hash = sum(dst.Bytes())
	return a, os.WriteFile(path, dst.Bytes(), 0644)
}

// RestartExit is reserved for a supervised worker requesting a verified target.
const RestartExit = 75
const ReadyByte = 0x52

var ErrRestart = errors.New("面板正在切换版本")

// SetClientHeader keeps GitHub compatibility while static download URLs are
// always constructed by this process, never taken from API JSON.
func SetClientHeader(r *http.Request) {
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "Forward-Go release checker")
}

func VerifyFile(raw []byte, expected Hash) error {
	if sum(raw) != expected {
		return errors.New("升级文件 SHA-256 或大小不匹配")
	}
	return nil
}
