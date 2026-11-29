package panel

import (
	"testing"

	"forward-go/internal/proto"
)

func TestUpgradeEligibilityUsesOnlyAgentVersion(t *testing.T) {
	s := &server{agentVersion: "2.2.2"}
	for _, tt := range []struct {
		version, core string
		online, want  bool
	}{
		{"2.2.1", "2.9.6", true, true},
		{"2.2.1", "2.9.6", false, false},
		{"2.2.2", "2.9.5", true, false},
		{"2.2.2+rebuild", "2.9.5", true, false},
		{"2.2.3", "2.9.5", true, false},
	} {
		n := node{Online: tt.online, AgentVersion: tt.version, CoreVersion: tt.core}
		if got := s.canUpgrade(n); got != tt.want {
			t.Errorf("%+v: got %t", tt, got)
		}
	}
}

func TestUpgradeEligibilityRejectsLocalImage(t *testing.T) {
	for _, version := range []string{"0.0.0-dev", "99.0.0-dev"} {
		s := &server{agentVersion: version}
		if s.canUpgrade(node{Online: true, AgentVersion: "2.2.2"}) {
			t.Fatalf("non-release version %s advertised as an update", version)
		}
	}
}

func TestReconcileUpgradeOnHello(t *testing.T) {
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	s := &server{db: db, agentVersion: "2.4.0"}

	seedNode := func(name, state, target, msg string) int64 {
		res, err := db.Exec(`INSERT INTO nodes(name,remark,token,created_at) VALUES(?,'',?,1)`, name, name+"-tok")
		if err != nil {
			t.Fatalf("insert node: %v", err)
		}
		id, _ := res.LastInsertId()
		if _, err := db.Exec(`INSERT INTO upgrades(node_id,state,msg,target,updated_at) VALUES(?,?,?,?,1)`, id, state, msg, target); err != nil {
			t.Fatalf("insert upgrade: %v", err)
		}
		return id
	}
	readUpgrade := func(id int64) (string, string) {
		var state, msg string
		if err := db.QueryRow(`SELECT state,msg FROM upgrades WHERE node_id=?`, id).Scan(&state, &msg); err != nil {
			t.Fatalf("read upgrade: %v", err)
		}
		return state, msg
	}
	auditCount := func(id int64) int {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE target_type='node' AND target_id=? AND success=1`, id).Scan(&n); err != nil {
			t.Fatalf("count audit: %v", err)
		}
		return n
	}

	// 1. failed + new version hello -> done (no success audit)
	id1 := seedNode("n1", "failed", "2.4.0", "升级超时")
	if err := s.reconcileUpgradeOnHello(id1, proto.Hello{Version: "2.4.0", CoreVersion: coreReleaseVersion}, 100); err != nil {
		t.Fatalf("case 1: %v", err)
	}
	if st, msg := readUpgrade(id1); st != "done" || msg != "" {
		t.Fatalf("case 1 want done/'', got %q/%q", st, msg)
	}
	if n := auditCount(id1); n != 0 {
		t.Fatalf("case 1 should not write upgrade success audit, got %d", n)
	}

	// 2. failed + old version hello -> remains failed
	id2 := seedNode("n2", "failed", "2.4.0", "升级超时")
	if err := s.reconcileUpgradeOnHello(id2, proto.Hello{Version: "2.3.3", CoreVersion: coreReleaseVersion}, 100); err != nil {
		t.Fatalf("case 2: %v", err)
	}
	if st, msg := readUpgrade(id2); st != "failed" || msg != "升级超时" {
		t.Fatalf("case 2 want failed/升级超时, got %q/%q", st, msg)
	}

	// 3. installing + target version hello -> done + success audit
	id3 := seedNode("n3", "installing", "2.4.0", "")
	if err := s.reconcileUpgradeOnHello(id3, proto.Hello{Version: "2.4.0", CoreVersion: coreReleaseVersion}, 100); err != nil {
		t.Fatalf("case 3: %v", err)
	}
	if st, msg := readUpgrade(id3); st != "done" || msg != "" {
		t.Fatalf("case 3 want done/'', got %q/%q", st, msg)
	}
	if n := auditCount(id3); n != 1 {
		t.Fatalf("case 3 want 1 upgrade success audit, got %d", n)
	}

	// 4. pending + old version hello -> remains pending
	id4 := seedNode("n4", "pending", "2.4.0", "")
	if err := s.reconcileUpgradeOnHello(id4, proto.Hello{Version: "2.3.3", CoreVersion: coreReleaseVersion}, 100); err != nil {
		t.Fatalf("case 4: %v", err)
	}
	if st, _ := readUpgrade(id4); st != "pending" {
		t.Fatalf("case 4 want pending, got %q", st)
	}
}
