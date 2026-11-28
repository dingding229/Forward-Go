package agent

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCoreDiagnostic(t *testing.T) {
	// Captured on the test server from the distributed 2.9.6 core while a
	// separate process listened on 127.0.0.1:30050. The child can exit zero.
	occupied, err := os.ReadFile("testdata/bind-in-use.log")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, output, want string }{
		{"real port collision", string(occupied), "监听端口被占用：[tcp]failed to bind 127.0.0.1:30050: Address in use (os error 98)"},
		{"known error takes precedence", "ERROR: Address already in use\nerror: worker exited\n", "监听端口被占用：ERROR: Address already in use"},
		{"permissions", "failed to bind: Permission denied (os error 13)\n", "权限不足：failed to bind: Permission denied (os error 13)"},
		{"DNS", "error: Name or service not known\n", "DNS 解析失败：error: Name or service not known"},
		{"useful error before note", "panicked at src/main.rs\nfailed to load certificate\nnote: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n", "failed to load certificate"},
		{"generic panic", "thread 'main' panicked at R" + "ealm_core/src/main.rs:0:0:\n", "thread 'main' panicked at fwd-core/src/main.rs:0:0:"},
		{"no identifying error", "inited: 127.0.0.1:30050\nnote: set RUST_BACKTRACE=1 to display a backtrace\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log tail
			// Output can be split across writer calls.
			m := len(tc.output) / 2
			_, _ = log.Write([]byte(tc.output[:m]))
			_, _ = log.Write([]byte(tc.output[m:]))
			if got := log.diagnostic(); got != tc.want {
				t.Fatalf("diagnostic=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestCoreDiagnosticUTF8Bound(t *testing.T) {
	var log tail
	_, _ = log.Write([]byte("error: " + strings.Repeat("测", 300)))
	got := log.diagnostic()
	if len(got) > 512 || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Fatalf("len=%d, valid=%v, clipped=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, "…"))
	}
}
