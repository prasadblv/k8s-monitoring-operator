package spi

import (
	"encoding/json"
	"testing"
)

// TestEvalResultAllowed covers the Allowed() semantics: empty decision and
// ALLOW permit; DENY/WAIVED/unknown do not (fail closed on unknown).
func TestEvalResultAllowed(t *testing.T) {
	cases := []struct {
		decision string
		want     bool
	}{
		{"", true},
		{DecisionAllow, true},
		{DecisionDeny, false},
		{DecisionWaived, false},
		{"MAYBE", false},
	}
	for _, tc := range cases {
		if got := (EvalResult{Decision: tc.decision}).Allowed(); got != tc.want {
			t.Fatalf("Allowed(decision=%q) = %v, want %v", tc.decision, got, tc.want)
		}
	}
}

// TestUnmarshalResult covers Contract 5 result decoding: valid payloads
// decode, an empty decision fails closed to DENY, and malformed JSON fails
// closed with an error.
func TestUnmarshalResult(t *testing.T) {
	t.Run("valid allow", func(t *testing.T) {
		res, err := UnmarshalResult([]byte(`{"decision":"ALLOW","reason":"ok","policyId":"p1","severity":"HIGH","evaluatorName":"pod-security"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != DecisionAllow || res.Reason != "ok" || res.PolicyID != "p1" ||
			res.Severity != SeverityHigh || res.EvaluatorName != "pod-security" {
			t.Fatalf("decoded result wrong: %+v", res)
		}
	})

	t.Run("valid deny", func(t *testing.T) {
		res, err := UnmarshalResult([]byte(`{"decision":"DENY","reason":"privileged container"}`))
		if err != nil || res.Decision != DecisionDeny {
			t.Fatalf("result = %+v err = %v", res, err)
		}
	})

	t.Run("empty decision fails closed", func(t *testing.T) {
		res, err := UnmarshalResult([]byte(`{"reason":"no decision field"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != DecisionDeny {
			t.Fatalf("empty decision must default to DENY, got %q", res.Decision)
		}
	})

	t.Run("malformed JSON fails closed", func(t *testing.T) {
		res, err := UnmarshalResult([]byte(`{not json`))
		if err == nil {
			t.Fatal("malformed JSON must return an error")
		}
		if res.Decision != DecisionDeny {
			t.Fatalf("malformed JSON must default to DENY, got %q", res.Decision)
		}
	})

	t.Run("affected packages and metadata", func(t *testing.T) {
		res, err := UnmarshalResult([]byte(`{"decision":"DENY","affectedPackages":["pkg1","pkg2"],"metadata":{"k":"v"}}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.AffectedPackages) != 2 || res.Metadata["k"] != "v" {
			t.Fatalf("result wrong: %+v", res)
		}
	})
}

// TestPipelineResultJSONShape verifies the Contract 5 pipeline result wire
// shape round-trips through JSON.
func TestPipelineResultJSONShape(t *testing.T) {
	res := PipelineResult{
		Allowed:  false,
		Decision: DecisionDeny,
		Reason:   "denied by policy",
		Results: []PolicyResult{{
			PolicyID: "p1", PolicyName: "pol", Decision: DecisionDeny,
			Reason: "why", Mode: "Enforce", EvaluatorName: "pod-security",
		}},
		Annotations: map[string]string{"security.policy.engine/warning-p1": "why"},
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back PipelineResult
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Decision != res.Decision || back.Allowed != res.Allowed || len(back.Results) != 1 {
		t.Fatalf("round-trip mismatch: %+v", back)
	}
}