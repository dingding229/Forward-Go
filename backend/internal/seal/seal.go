// Package seal authenticates distribution artifacts across tools and platforms.
package seal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// Set by the distribution build. Never embed a private seed.
var PublicKeys string

func Version(v string) string {
	if len(v) < 1 || len(v) > 96 || strings.ContainsAny(v, " \r\n\t") {
		return ""
	}
	plain := strings.TrimPrefix(v, "v")
	if strings.Count(strings.SplitN(strings.SplitN(plain, "-", 2)[0], "+", 2)[0], ".") != 2 || !semver.IsValid("v"+plain) {
		return ""
	}
	return plain
}

func Newer(next, current string) bool {
	n, c := Version(next), Version(current)
	// Local builds and prereleases are never eligible update targets, even
	// when their numeric version would otherwise outrank a released version.
	return n != "" && c != "" && semver.Prerelease("v"+n) == "" && semver.Compare("v"+n, "v"+c) > 0
}

func ParseKeys(raw string) ([]ed25519.PublicKey, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
	if len(fields) < 1 || len(fields) > 2 {
		return nil, fmt.Errorf("必须配置 1 或 2 把签名公钥")
	}
	out := make([]ed25519.PublicKey, 0, len(fields))
	for _, v := range fields {
		b, err := base64.StdEncoding.Strict().DecodeString(v)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("签名公钥无效")
		}
		out = append(out, ed25519.PublicKey(b))
	}
	return out, nil
}

func Trusted() ([]ed25519.PublicKey, error) { return ParseKeys(PublicKeys) }

func Keygen() (string, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

func Seed(s string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, fmt.Errorf("签名私钥必须为 base64 编码的 32 字节 seed")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

func Payload(contents []byte, tool, arch, version string) ([]byte, error) {
	v := Version(version)
	if v == "" || v != version || (tool != "fwd-agent" && tool != "fwd-core") || (arch != "amd64" && arch != "arm64") {
		return nil, fmt.Errorf("签名文件名、架构或版本无效")
	}
	return fmt.Appendf(nil, "Forward-Go distribution v1\n%s\n%s\n%s\n%x\n", tool, arch, v, sha256.Sum256(contents)), nil
}

func Signature(raw string) ([]byte, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(raw))
	if err != nil || len(b) != ed25519.SignatureSize {
		return nil, fmt.Errorf("签名格式无效")
	}
	return b, nil
}

func Verify(keys []ed25519.PublicKey, contents []byte, sig, tool, arch, version string) error {
	b, err := Signature(sig)
	if err != nil {
		return err
	}
	msg, err := Payload(contents, tool, arch, version)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if ed25519.Verify(k, msg, b) {
			return nil
		}
	}
	return fmt.Errorf("签名校验失败，已拒绝更新")
}

func Envelope(raw string) (release, signature string, err error) {
	f := strings.Fields(raw)
	if len(f) != 2 || Version(f[0]) != f[0] || f[0] == "" {
		return "", "", fmt.Errorf("签名封装无效")
	}
	if _, err = Signature(f[1]); err != nil {
		return "", "", err
	}
	return f[0], f[1], nil
}
