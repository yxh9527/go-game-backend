package dao

import "testing"

func TestAgentPoolControlModeDefaultsEnforce(t *testing.T) {
	InvalidatePoolControlPolicyCache()
	SetPoolControlPolicyCacheForTest(DefaultPoolControlPolicy())
	defer InvalidatePoolControlPolicyCache()

	if got := AgentPoolControlMode(7); got != PoolControlModeEnforce {
		t.Fatalf("default mode=%s want enforce", got)
	}
}

func TestAgentPoolControlModePerAgentShadow(t *testing.T) {
	InvalidatePoolControlPolicyCache()
	SetPoolControlPolicyCacheForTest(&PoolControlPolicy{
		DefaultMode: PoolControlModeEnforce,
		Agents: map[string]string{
			"7":  PoolControlModeShadow,
			"12": PoolControlModeEnforce,
		},
		Version: 2,
	})
	defer InvalidatePoolControlPolicyCache()

	if got := AgentPoolControlMode(7); got != PoolControlModeShadow {
		t.Fatalf("agent 7 mode=%s want shadow", got)
	}
	if got := AgentPoolControlMode(12); got != PoolControlModeEnforce {
		t.Fatalf("agent 12 mode=%s want enforce", got)
	}
	if got := AgentPoolControlMode(99); got != PoolControlModeEnforce {
		t.Fatalf("unset agent mode=%s want enforce", got)
	}
}

func TestAgentPoolControlModeInvalidFallsBackEnforce(t *testing.T) {
	InvalidatePoolControlPolicyCache()
	SetPoolControlPolicyCacheForTest(&PoolControlPolicy{
		DefaultMode: "weird",
		Agents: map[string]string{
			"3": "nope",
		},
	})
	defer InvalidatePoolControlPolicyCache()

	if got := AgentPoolControlMode(1); got != PoolControlModeEnforce {
		t.Fatalf("invalid default mode=%s want enforce", got)
	}
	if got := AgentPoolControlMode(3); got != PoolControlModeEnforce {
		t.Fatalf("invalid agent mode=%s want enforce", got)
	}
}
