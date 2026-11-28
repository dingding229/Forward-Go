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
	if !Newer("0.2.4-edge.10", "0.2.4-edge.9") || !Newer("2.0.0", "0.2.4-edge.10") || Newer("2.0.0+other", "2.0.0") || Newer("1.0.0", "2.0.0") || Newer("bogus", "2.0.0") {
		t.Fatal("bad downgrade decision")
	}
}
