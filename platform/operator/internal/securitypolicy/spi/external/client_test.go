package external

import (
	"crypto/tls"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCircuitBreaker_AllowThenOpen(t *testing.T) {
	cb := newCircuitBreaker()

	// First 4 failures should be allowed
	for i := 0; i < CircuitBreakerThreshold-1; i++ {
		assert.True(t, cb.allow())
		cb.recordFailure()
	}

	// 5th failure opens the breaker
	assert.True(t, cb.allow())
	cb.recordFailure()

	// Now breaker is open
	assert.False(t, cb.allow())
}

func TestCircuitBreaker_SuccessResets(t *testing.T) {
	cb := newCircuitBreaker()

	// Fail 3 times
	for i := 0; i < 3; i++ {
		cb.allow()
		cb.recordFailure()
	}

	// Success should reset
	cb.recordSuccess()

	// Should be allowed again
	assert.True(t, cb.allow())
}

func TestCircuitBreaker_HalfOpenAfterTimeout(t *testing.T) {
	cb := &circuitBreaker{
		threshold:   2,
		openTimeout: 50 * time.Millisecond,
		halfOpenMax: 1,
		now:         time.Now,
	}

	// Open the breaker
	cb.allow()
	cb.recordFailure()
	cb.allow()
	cb.recordFailure()

	assert.False(t, cb.allow())

	// Wait for open timeout
	time.Sleep(60 * time.Millisecond)

	// Should allow one half-open probe
	assert.True(t, cb.allow())
}

func TestCircuitBreaker_HalfOpenMaxProbes(t *testing.T) {
	cb := &circuitBreaker{
		threshold:   1,
		openTimeout: 50 * time.Millisecond,
		halfOpenMax: 2,
		now:         time.Now,
	}

	// Open the breaker
	cb.allow()
	cb.recordFailure()

	time.Sleep(60 * time.Millisecond)

	// First probe allowed
	assert.True(t, cb.allow())
	// Second probe allowed
	assert.True(t, cb.allow())
	// Third probe denied
	assert.False(t, cb.allow())
}

func TestTLSConfig_NoCA(t *testing.T) {
	tlsMat := TLSMaterial{}
	cfg, err := tlsMat.TLSConfig()
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS12), cfg.MinVersion)
	assert.Nil(t, cfg.RootCAs)
}

func TestTLSConfig_InvalidCA(t *testing.T) {
	tlsMat := TLSMaterial{CAPEM: []byte("not a cert")}
	_, err := tlsMat.TLSConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid PEM")
}

func TestTLSConfig_InvalidKeyPair(t *testing.T) {
	cert := []byte("-----BEGIN CERTIFICATE-----\nMIIB...\n-----END CERTIFICATE-----")
	key := []byte("-----BEGIN PRIVATE KEY-----\ninvalid...\n-----END PRIVATE KEY-----")
	tlsMat := TLSMaterial{CertPEM: cert, KeyPEM: key}
	_, err := tlsMat.TLSConfig()
	require.Error(t, err)
}

func TestExternalEvaluator_New(t *testing.T) {
	// Test with nil client (will create default)
	eval, err := NewExternalEvaluator(AdapterOptions{
		Name:     "my-external",
		Endpoint: "https://example.com",
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "my-external", eval.Name())
	assert.Equal(t, "Custom", eval.Kind())
}

func TestExternalEvaluator_RejectsBuiltinName(t *testing.T) {
	_, err := NewExternalEvaluator(AdapterOptions{
		Name:     "pod-security", // Builtin name
		Endpoint: "https://example.com",
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot override built-in evaluator")
}

func TestExternalEvaluator_RejectsInvalidEndpoint(t *testing.T) {
	_, err := NewExternalEvaluator(AdapterOptions{
		Name:     "my-external",
		Endpoint: "http://example.com", // Not https
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be an https URL")

	_, err = NewExternalEvaluator(AdapterOptions{
		Name:     "my-external",
		Endpoint: "not-a-url",
	}, nil)
	require.Error(t, err)
}

func TestEvaluateWireResult_ToSPI(t *testing.T) {
	tests := []struct {
		name       string
		wire       EvaluateWireResult
		wantDecision string
		wantReason   string
	}{
		{
			name:       "ALLOW",
			wire:       EvaluateWireResult{Decision: "ALLOW", Reason: "ok", PolicyID: "pol-1"},
			wantDecision: "ALLOW",
			wantReason:   "ok",
		},
		{
			name:       "DENY",
			wire:       EvaluateWireResult{Decision: "DENY", Reason: "blocked", PolicyID: "pol-1"},
			wantDecision: "DENY",
			wantReason:   "blocked",
		},
		{
			name:       "WAIVED",
			wire:       EvaluateWireResult{Decision: "WAIVED", Reason: "waived", PolicyID: "pol-1"},
			wantDecision: "WAIVED",
			wantReason:   "waived",
		},
		{
			name:       "invalid decision fails closed",
			wire:       EvaluateWireResult{Decision: "INVALID", Reason: "", PolicyID: "pol-1"},
			wantDecision: "DENY",
			wantReason:   "adapter returned an invalid decision; denied fail closed",
		},
		{
			name:       "empty decision fails closed",
			wire:       EvaluateWireResult{Decision: "", Reason: "", PolicyID: "pol-1"},
			wantDecision: "DENY",
			wantReason:   "adapter returned an invalid decision; denied fail closed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := tt.wire.ToSPI()
			assert.Equal(t, tt.wantDecision, res.Decision)
			assert.Equal(t, tt.wantReason, res.Reason)
			assert.Equal(t, "pol-1", res.PolicyID)
		})
	}
}
