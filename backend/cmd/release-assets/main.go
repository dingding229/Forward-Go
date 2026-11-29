// Command release-assets checks signing configuration and signs distribution files.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"forward-go/internal/panelupdate"
	"forward-go/internal/seal"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	stage := flag.String("dir", "artifacts", "distribution directory")
	version := flag.String("version", "", "semantic version")
	check := flag.Bool("check", false, "validate keys and print only the public keys")
	pubfile := flag.String("public", "release/signing.pub", "formal public keys")
	binaries := flag.String("panel-binaries", "", "multi-platform Docker panel export")
	out := flag.String("panel-out", "", "signed panel package output")
	changelog := flag.String("changelog", "../CHANGELOG.md", "panel changelog")
	flag.Parse()
	key, err := seal.Seed(os.Getenv("RELEASE_SIGNING_KEY"))
	if err != nil {
		return fmt.Errorf("RELEASE_SIGNING_KEY not configured correctly: %w", err)
	}
	raw, err := os.ReadFile(*pubfile)
	if err != nil {
		return err
	}
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(l)
		if s != "" && !strings.HasPrefix(s, "#") {
			lines = append(lines, s)
		}
	}
	str := strings.Join(lines, ",")
	pubs, err := seal.ParseKeys(str)
	if err != nil {
		return err
	}
	pub := key.Public().(ed25519.PublicKey)
	ok := false
	for _, k := range pubs {
		if bytes.Equal(pub, k) {
			ok = true
			break
		}
	}
	if !ok {
		return errors.New("release seed does not match the configured public keys")
	}
	if *check {
		fmt.Println(str)
		return nil
	}
	if seal.Version(*version) == "" || seal.Version(*version) != *version {
		return errors.New("invalid signing version")
	}
	if *binaries != "" || *out != "" {
		if *binaries == "" || *out == "" {
			return errors.New("panel-binaries and panel-out must be supplied together")
		}
		return panelupdate.Publish(*out, *binaries, *stage, *changelog, *version, key)
	}
	manifest := fmt.Sprintf("# version=%s\n", *version)
	for _, arch := range []string{"amd64", "arm64"} {
		for _, tool := range []string{"fwd-agent", "fwd-core"} {
			relative := arch + "/" + tool
			path := filepath.Join(*stage, relative)
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			payload, err := seal.Payload(b, tool, arch, *version)
			if err != nil {
				return err
			}
			sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))
			if err = os.WriteFile(path+".sig", []byte(*version+" "+sig+"\n"), 0644); err != nil {
				return err
			}
			manifest += fmt.Sprintf("%x  %s  %s\n", sha256.Sum256(b), relative, sig)
		}
	}
	return os.WriteFile(filepath.Join(*stage, "checksums.txt"), []byte(manifest), 0644)
}
