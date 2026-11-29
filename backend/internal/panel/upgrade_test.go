package panel

import "testing"

func TestUpgradeEligibilityUsesOnlyAgentVersion(t *testing.T) {
	s := &server{agentVersion: "0.2.4-edge.10"}
	for _, tt := range []struct {
		version, core string
		online, want  bool
	}{
		{"0.2.4-edge.9", "2.9.6", true, true},
		{"0.2.4-edge.9", "2.9.6", false, false},
		{"0.2.4-edge.10", "2.9.5", true, false},
		{"0.2.4-edge.10+rebuild", "2.9.5", true, false},
		{"0.2.4-edge.11", "2.9.5", true, false},
	} {
		n := node{Online: tt.online, AgentVersion: tt.version, CoreVersion: tt.core}
		if got := s.canUpgrade(n); got != tt.want {
			t.Errorf("%+v: got %t", tt, got)
		}
	}
}
