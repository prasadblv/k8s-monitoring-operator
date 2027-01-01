// Package audit implements the U5 security-policy decision audit record and
// hash-chained AuditAnchor writer (Contracts 11 and 25).
package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Actor identifies who triggered a decision (Contract 25).
type Actor struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// PolicyDecision is the audited outcome of one admission or policy evaluation.
// JSON tags follow Contract 25.
type PolicyDecision struct {
	TenantID      string            `json:"tenantId"`
	ClusterID     string            `json:"clusterId"`
	Namespace     string            `json:"namespace"`
	Workload      string            `json:"workload"`
	Pod           string            `json:"pod,omitempty"`
	Actor         Actor             `json:"actor"`
	PolicyID      string            `json:"policyId"`
	PolicyVersion string            `json:"policyVersion,omitempty"`
	Action        string            `json:"action,omitempty"`
	Decision      string            `json:"decision"`
	Reason        string            `json:"reason,omitempty"`
	Inputs        map[string]string `json:"inputs,omitempty"`
	Timestamp     time.Time         `json:"timestamp"`

	// Chain linkage fields assigned by the Writer.
	DecisionUID string `json:"decisionUid,omitempty"`
	Sequence    int64  `json:"sequence,omitempty"`
	PrevHash    string `json:"prevHash,omitempty"`
	PayloadHash string `json:"payloadHash,omitempty"`
}

// DecisionSink persists a PolicyDecision. A write error must fail admission
// closed.
type DecisionSink interface {
	Write(ctx context.Context, d PolicyDecision) error
}

// redactedKeys are input keys whose values are never recorded.
var redactedKeys = []string{"token", "secret", "password", "passwd", "authorization", "apikey", "api_key", "credential", "privatekey"}

// SanitizeDecision returns a copy of d with secret-like inputs redacted and
// oversized values truncated. Never mutates the caller's map.
func SanitizeDecision(d PolicyDecision) PolicyDecision {
	out := d
	if d.Inputs == nil {
		return out
	}
	clean := make(map[string]string, len(d.Inputs))
	for k, v := range d.Inputs {
		lk := strings.ToLower(k)
		redact := false
		for _, rk := range redactedKeys {
			if strings.Contains(lk, rk) {
				redact = true
				break
			}
		}
		if redact {
			clean[k] = "[REDACTED]"
			continue
		}
		clean[k] = SanitizeString(v)
	}
	out.Inputs = clean
	out.Reason = SanitizeString(out.Reason)
	return out
}

// SanitizeString strips control characters and truncates long strings.
func SanitizeString(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	const maxLen = 512
	if len(s) > maxLen {
		s = s[:maxLen] + "...[truncated]"
	}
	return s
}

// CanonicalHash returns the SHA-256 hex digest of the decision payload with
// its chain fields cleared.
func CanonicalHash(d PolicyDecision) string {
	c := d
	c.DecisionUID = ""
	c.Sequence = 0
	c.PrevHash = ""
	c.PayloadHash = ""
	c.Timestamp = c.Timestamp.UTC()
	raw, err := json.Marshal(c)
	if err != nil {
		// PolicyDecision contains only marshalable fields; fall back to reason.
		raw = []byte(c.Reason)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// NewUUIDv7 generates an RFC 9562 UUIDv7 using time t and crypto/rand.
func NewUUIDv7(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UTC().UnixMilli())
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms<<16)
	copy(b[:6], ts[2:8])
	_, _ = rand.Read(b[6:])
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// MemorySink keeps decisions in a bounded in-memory ring for the Contract 11
// status endpoint. It implements DecisionSink.
type MemorySink struct {
	mu        sync.RWMutex
	limit     int
	decisions []PolicyDecision
}

// NewMemorySink creates a sink retaining at most limit decisions (default 1000).
func NewMemorySink(limit int) *MemorySink {
	if limit <= 0 {
		limit = 1000
	}
	return &MemorySink{limit: limit}
}

// Write appends a sanitized decision.
func (m *MemorySink) Write(_ context.Context, d PolicyDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.decisions = append(m.decisions, SanitizeDecision(d))
	if len(m.decisions) > m.limit {
		m.decisions = m.decisions[len(m.decisions)-m.limit:]
	}
	return nil
}

// Query filters decisions by tenant, cluster and since, returning at most
// limit results.
func (m *MemorySink) Query(tenantID, clusterID string, since time.Time, limit int) []PolicyDecision {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	out := make([]PolicyDecision, 0, limit)
	for _, d := range m.decisions {
		if tenantID != "" && d.TenantID != tenantID {
			continue
		}
		if clusterID != "" && d.ClusterID != clusterID {
			continue
		}
		if !since.IsZero() && d.Timestamp.Before(since) {
			continue
		}
		out = append(out, d)
		if len(out) == limit {
			break
		}
	}
	return out
}

// CountsByPolicy returns per-policy decision counts for decisions at or after
// since keyed by policyId.
func (m *MemorySink) CountsByPolicy(since time.Time) map[string]int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, d := range m.decisions {
		if !since.IsZero() && d.Timestamp.Before(since) {
			continue
		}
		out[d.PolicyID]++
	}
	return out
}

// Len reports the number of retained decisions.
func (m *MemorySink) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.decisions)
}
