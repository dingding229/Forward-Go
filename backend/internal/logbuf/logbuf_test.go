package logbuf

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactionAndRing(t *testing.T) {
	r := New[Entry](2)
	var console bytes.Buffer
	log := slog.New(Tee(slog.NewTextHandler(&console, nil), r)).WithGroup("test").With("password", "personal-pass")
	log.Info("should be evicted")
	log.Info("[Forward-Go] 首次注册密钥: SOLE-SETUP-KEY（仅在完成注册前有效）", "node_token", "TEST-NODE-TOKEN")
	log.Warn("[Forward-Go] 密码重置码: RESET-ONLY（15 分钟内有效）", slog.Group("request", slog.String("authorization", "JWT-VALUE"), slog.String("public", "visible")))
	rows := r.Last(4)
	if len(rows) != 2 || rows[1].Level != "warn" || rows[1].Attrs["test.request.public"] != "visible" {
		t.Fatal(rows)
	}
	b, _ := json.Marshal(rows)
	for _, v := range []string{"personal-pass", "SOLE-SETUP-KEY", "TEST-NODE-TOKEN", "RESET-ONLY", "JWT-VALUE", "should be evicted"} {
		if bytes.Contains(b, []byte(v)) {
			t.Fatalf("buffer leaked %q", v)
		}
	}
	if !bytes.Contains(b, []byte("****")) || !strings.Contains(console.String(), "SOLE-SETUP-KEY") || !strings.Contains(console.String(), "RESET-ONLY") {
		t.Fatal("operator-only logs or redaction missing")
	}
}
