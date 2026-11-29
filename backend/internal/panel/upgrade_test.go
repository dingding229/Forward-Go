package panel

import "testing"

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
