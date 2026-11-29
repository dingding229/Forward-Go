package seal

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestSignatureBindsVersionNameArchitectureAndBytes(t *testing.T) {
	pub, seed, err := Keygen()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := Seed(seed)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := ParseKeys(pub)
	if err != nil {
		t.Fatal(err)
	}
	file := []byte("fixture")
	msg, err := Payload(file, "fwd-core", "amd64", "2.0.0")
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(ed25519.Sign(signer, msg))
	version, sig, err := Envelope("2.0.0 " + encoded + "\n")
	if err != nil || version != "2.0.0" {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file                []byte
		tool, arch, version string
		valid               bool
	}{
		{file, "fwd-core", "amd64", "2.0.0", true},
		{[]byte("modified"), "fwd-core", "amd64", "2.0.0", false},
		{file, "fwd-agent", "amd64", "2.0.0", false},
		{file, "fwd-core", "arm64", "2.0.0", false},
		{file, "fwd-core", "amd64", "2.0.1", false},
	} {
		if (Verify(keys, tc.file, sig, tc.tool, tc.arch, tc.version) == nil) != tc.valid {
			t.Fatal(tc)
		}
	}
}

func TestNewerRequiresStableTarget(t *testing.T) {
	for _, tc := range []struct {
		next, current string
		want          bool
	}{
		{"2.2.3", "2.2.2", true},
		{"2.2.2", "0.0.0-dev", true},
		{"0.0.0-dev", "2.2.2", false},
		{"99.0.0-dev.3", "2.2.2", false},
		{"99.0.0-rc.1", "2.2.2", false},
		{"2.2.2+other", "2.2.2", false},
		{"2.2.1", "2.2.2", false},
		{"bogus", "2.2.2", false},
	} {
		if got := Newer(tc.next, tc.current); got != tc.want {
			t.Errorf("Newer(%q, %q) = %t, want %t", tc.next, tc.current, got, tc.want)
		}
	}
}
