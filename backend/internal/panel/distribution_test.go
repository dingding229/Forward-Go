package panel

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"forward-go/internal/seal"
)

func TestPublicAgentDistribution(t *testing.T) {
	s, _ := testPanel(t)
	const payload = "binary content"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	manifest := fmt.Sprintf("%s  amd64/fwd-agent\n%s  arm64/fwd-core\n", sum, sum)
	pub, _, err := seal.Keygen()
	if err != nil {
		t.Fatal(err)
	}
	s.distribution = agentAssets{fstest.MapFS{
		"checksums.txt":   {Data: []byte(manifest)},
		"signing.pub":     {Data: []byte(pub + "\n")},
		"amd64/fwd-agent": {Data: []byte(payload)},
		"arm64/fwd-core":  {Data: []byte(payload)},
	}}
	h := s.handler()
	w := request(t, h, "GET", "/agent/install.sh", "", "", 200)
	if !strings.Contains(w.Body.String(), "public_keys='"+pub+"'") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/x-shellscript") {
		t.Fatal("not the embedded installer")
	}
	if w = request(t, h, "GET", "/agent/checksums.txt", "", "", 200); w.Body.String() != manifest {
		t.Fatal("wrong checksum list")
	}
	for _, endpoint := range []string{"/agent/download/fwd-agent?arch=amd64", "/agent/download/fwd-core?arch=arm64"} {
		w = request(t, h, "GET", endpoint, "", "", 200)
		if w.Body.String() != payload || w.Header().Get("X-Checksum-Sha256") != sum || w.Header().Get("Content-Type") != "application/octet-stream" {
			t.Fatal("invalid binary response")
		}
		w = request(t, h, "HEAD", endpoint, "", "", 200)
		if w.Body.Len() != 0 || w.Header().Get("X-Checksum-Sha256") != sum {
			t.Fatal("invalid HEAD")
		}
	}
	request(t, h, http.MethodGet, "/agent/download/fwd-agent?arch=../../", "", "", 400)
	request(t, h, http.MethodGet, "/agent/download/fwd-agent", "", "", 400)
	request(t, h, http.MethodGet, "/agent/download/fwd-core?arch=amd64", "", "", 404)
	request(t, h, http.MethodGet, "/agent/unknown", "", "", 404)
	request(t, h, http.MethodPost, "/agent/install.sh", "", "", 405)
}

func TestAgentUpgradeUsesActiveDistribution(t *testing.T) {
	s, _ := testPanel(t)
	const agentSum = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const coreSum = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	s.distribution = agentAssets{fstest.MapFS{"checksums.txt": {Data: []byte(
		agentSum + "  amd64/fwd-agent\n" + coreSum + "  amd64/fwd-core\n",
	)}}}
	job, err := s.job("amd64")
	if err != nil || job.AgentSHA != agentSum || job.CoreSHA != coreSum || job.Version != s.agentVersion {
		t.Fatalf("job does not match active distribution: %+v, %v", job, err)
	}
}
