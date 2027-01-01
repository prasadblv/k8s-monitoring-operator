package audit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeDecision_RedactsSecrets(t *testing.T) {
	d := PolicyDecision{
		Inputs: map[string]string{
			"password":        "secret123",
			"api_key":         "key456",
			"normal_field":    "value",
			"AUTHORIZATION":   "Bearer token",
			"PrivateKey":      "-----BEGIN RSA PRIVATE KEY-----",
		},
		Reason: "auth failed due to password",
	}

	sanitized := SanitizeDecision(d)

	assert.Equal(t, "[REDACTED]", sanitized.Inputs["password"])
	assert.Equal(t, "[REDACTED]", sanitized.Inputs["api_key"])
	assert.Equal(t, "[REDACTED]", sanitized.Inputs["AUTHORIZATION"])
	assert.Equal(t, "[REDACTED]", sanitized.Inputs["PrivateKey"])
	assert.Equal(t, "value", sanitized.Inputs["normal_field"])
	// Reason is sanitized via SanitizeString (strips control chars, truncates)
	assert.Equal(t, "auth failed due to password", sanitized.Reason)
}

func TestSanitizeDecision_NilInputs(t *testing.T) {
	d := PolicyDecision{
		Inputs: nil,
		Reason: "some reason",
	}

	sanitized := SanitizeDecision(d)
	// SanitizeDecision returns early if Inputs is nil, so out.Inputs remains nil
	assert.Nil(t, sanitized.Inputs)
	assert.Equal(t, "some reason", sanitized.Reason)
}

func TestSanitizeString_TruncatesLong(t *testing.T) {
	long := strings.Repeat("a", 600)
	sanitized := SanitizeString(long)
	assert.LessOrEqual(t, len(sanitized), 526) // 512 + len("...[truncated]") = 14
	assert.Contains(t, sanitized, "...[truncated]")
}

func TestSanitizeString_StripsControlChars(t *testing.T) {
	input := "hello\nworld\t\x00\x7f"
	sanitized := SanitizeString(input)
	assert.NotContains(t, sanitized, "\n")
	assert.NotContains(t, sanitized, "\t")
	assert.NotContains(t, sanitized, "\x00")
	assert.NotContains(t, sanitized, "\x7f")
}

func TestCanonicalHash_StableAndDeterministic(t *testing.T) {
	d := PolicyDecision{
		TenantID:      "tenant-a",
		ClusterID:     "cluster-1",
		Namespace:     "prod",
		Workload:      "Deployment/myapp",
		Actor:         Actor{Kind: "User", Name: "alice@example.com"},
		PolicyID:      "pol-123",
		PolicyVersion: "1",
		Action:        "CREATE",
		Decision:      "DENY",
		Reason:        "Privileged container not allowed",
		Inputs:        map[string]string{"fieldPath": "spec.template.spec.containers[0].securityContext.privileged", "value": "true"},
		Timestamp:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	hash1 := CanonicalHash(d)
	hash2 := CanonicalHash(d)
	assert.Equal(t, hash1, hash2)
	assert.Len(t, hash1, 64) // SHA-256 hex = 64 chars
}

func TestCanonicalHash_IgnoresChainFields(t *testing.T) {
	d := PolicyDecision{
		TenantID:      "tenant-a",
		ClusterID:     "cluster-1",
		DecisionUID:   "uid-1",
		Sequence:      5,
		PrevHash:      "prev-hash",
		PayloadHash:   "payload-hash",
		Decision:      "ALLOW",
		Timestamp:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	hash1 := CanonicalHash(d)

	// Change chain fields
	d.DecisionUID = "uid-2"
	d.Sequence = 10
	d.PrevHash = "different"
	d.PayloadHash = "different"

	hash2 := CanonicalHash(d)
	assert.Equal(t, hash1, hash2, "CanonicalHash must ignore chain fields")
}

func TestNewUUIDv7_ValidFormat(t *testing.T) {
	u := NewUUIDv7(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	assert.Regexp(t, `^[a-f0-9]{8}-[a-f0-9]{4}-7[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`, u)
}

func TestMemorySink_WriteAndQuery(t *testing.T) {
	sink := NewMemorySink(10)
	ctx := context.Background()

	d := PolicyDecision{
		TenantID:  "tenant-a",
		ClusterID: "cluster-1",
		Decision:  "ALLOW",
		Timestamp: time.Now().UTC(),
	}

	err := sink.Write(ctx, d)
	require.NoError(t, err)
	assert.Equal(t, 1, sink.Len())

	results := sink.Query("tenant-a", "cluster-1", time.Time{}, 10)
	require.Len(t, results, 1)
	assert.Equal(t, "ALLOW", results[0].Decision)
}

func TestMemorySink_QueryFilters(t *testing.T) {
	sink := NewMemorySink(10)
	ctx := context.Background()

	now := time.Now().UTC()
	sink.Write(ctx, PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-1", Decision: "ALLOW", Timestamp: now.Add(-time.Hour)})
	sink.Write(ctx, PolicyDecision{TenantID: "tenant-b", ClusterID: "cluster-1", Decision: "DENY", Timestamp: now})
	sink.Write(ctx, PolicyDecision{TenantID: "tenant-a", ClusterID: "cluster-2", Decision: "ALLOW", Timestamp: now})

	// Filter by tenant
	results := sink.Query("tenant-a", "", time.Time{}, 10)
	assert.Len(t, results, 2)

	// Filter by cluster
	results = sink.Query("", "cluster-1", time.Time{}, 10)
	assert.Len(t, results, 2)

	// Filter by since
	results = sink.Query("", "", now.Add(-30*time.Minute), 10)
	assert.Len(t, results, 2)

	// Filter by limit
	results = sink.Query("", "", time.Time{}, 1)
	assert.Len(t, results, 1)
}

func TestMemorySink_EvictionOnLimit(t *testing.T) {
	sink := NewMemorySink(3)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		sink.Write(ctx, PolicyDecision{
			TenantID:  "tenant-a",
			Decision:  "ALLOW",
			Timestamp: time.Now().UTC(),
		})
	}

	assert.Equal(t, 3, sink.Len())
}

func TestMemorySink_CountsByPolicy(t *testing.T) {
	sink := NewMemorySink(100)
	ctx := context.Background()

	sink.Write(ctx, PolicyDecision{PolicyID: "pol-1", Decision: "ALLOW", Timestamp: time.Now().UTC()})
	sink.Write(ctx, PolicyDecision{PolicyID: "pol-1", Decision: "DENY", Timestamp: time.Now().UTC()})
	sink.Write(ctx, PolicyDecision{PolicyID: "pol-2", Decision: "ALLOW", Timestamp: time.Now().UTC()})

	counts := sink.CountsByPolicy(time.Time{})
	assert.Equal(t, 2, counts["pol-1"])
	assert.Equal(t, 1, counts["pol-2"])
}

func TestMemorySink_CountsByPolicy_FiltersSince(t *testing.T) {
	sink := NewMemorySink(100)
	ctx := context.Background()

	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	sink.Write(ctx, PolicyDecision{PolicyID: "pol-1", Timestamp: old})
	sink.Write(ctx, PolicyDecision{PolicyID: "pol-2", Timestamp: now})

	counts := sink.CountsByPolicy(now.Add(-time.Hour))
	assert.Equal(t, 1, counts["pol-2"])
	assert.Zero(t, counts["pol-1"])
}
