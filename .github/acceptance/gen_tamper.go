package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"forward-go/internal/panelupdate"
	"forward-go/internal/seal"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func copyDir(src, dst string) {
	must(os.MkdirAll(dst, 0755))
	entries, err := os.ReadDir(src)
	must(err)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		must(err)
		must(os.WriteFile(filepath.Join(dst, e.Name()), b, 0644))
	}
}

func sign(priv ed25519.PrivateKey, msg []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)) + "\n")
}

func main() {
	src, outRoot := os.Args[1], os.Args[2]
	priv, err := seal.PrivateKey(os.Getenv("RELEASE_SIGNING_KEY"))
	must(err)

	// 1. bad-sig: corrupt manifest signature
	d1 := filepath.Join(outRoot, "v2.4.1-bad-sig")
	copyDir(src, d1)
	sigPath := filepath.Join(d1, panelupdate.SignatureName)
	sb, err := os.ReadFile(sigPath)
	must(err)
	if sb[0] == 'A' {
		sb[0] = 'B'
	} else {
		sb[0] = 'A'
	}
	must(os.WriteFile(sigPath, sb, 0644))

	// 2. mod-manifest: modify manifest JSON without re-signing
	d2 := filepath.Join(outRoot, "v2.4.1-mod-manifest")
	copyDir(src, d2)
	mPath := filepath.Join(d2, panelupdate.ManifestName)
	mb, err := os.ReadFile(mPath)
	must(err)
	must(os.WriteFile(mPath, append(mb, ' '), 0644))

	// 3. bad-hash: flip a byte in amd64 archive without re-signing
	d3 := filepath.Join(outRoot, "v2.4.1-bad-hash")
	copyDir(src, d3)
	aPath := filepath.Join(d3, panelupdate.PackageName("amd64"))
	ab, err := os.ReadFile(aPath)
	must(err)
	ab[len(ab)-1] ^= 0xff
	must(os.WriteFile(aPath, ab, 0644))

	// 4. wrong-arch: validly signed manifest containing only arm64
	d4 := filepath.Join(outRoot, "v2.4.1-wrong-arch")
	copyDir(src, d4)
	var m4 panelupdate.Manifest
	must(json.Unmarshal(mb, &m4))
	delete(m4.Assets, "amd64")
	raw4, err := json.MarshalIndent(m4, "", "  ")
	must(err)
	must(os.WriteFile(filepath.Join(d4, panelupdate.ManifestName), raw4, 0644))
	must(os.WriteFile(filepath.Join(d4, panelupdate.SignatureName), sign(priv, panelupdate.Message(raw4)), 0644))

	// 5. path-traversal: validly signed tar.gz containing ../escape and symlink
	d5 := filepath.Join(outRoot, "v2.4.1-path-traversal")
	copyDir(src, d5)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	payload := []byte("evil")
	must(tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0644, Size: int64(len(payload)), Typeflag: tar.TypeReg}))
	_, err = tw.Write(payload)
	must(err)
	must(tw.WriteHeader(&tar.Header{Name: "evil-link", Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}))
	must(tw.Close())
	must(gz.Close())
	evilTar := buf.Bytes()
	var m5 panelupdate.Manifest
	must(json.Unmarshal(mb, &m5))
	a5 := m5.Assets["amd64"]
	a5.Size = int64(len(evilTar))
	a5.SHA = fmt.Sprintf("%x", sha256.Sum256(evilTar))
	m5.Assets["amd64"] = a5
	raw5, err := json.MarshalIndent(m5, "", "  ")
	must(err)
	must(os.WriteFile(filepath.Join(d5, panelupdate.PackageName("amd64")), evilTar, 0644))
	must(os.WriteFile(filepath.Join(d5, panelupdate.PackageName("amd64")+".sig"), sign(priv, panelupdate.PackageMessage("2.4.1", "amd64", a5)), 0644))
	must(os.WriteFile(filepath.Join(d5, panelupdate.ManifestName), raw5, 0644))
	must(os.WriteFile(filepath.Join(d5, panelupdate.SignatureName), sign(priv, panelupdate.Message(raw5)), 0644))
}
