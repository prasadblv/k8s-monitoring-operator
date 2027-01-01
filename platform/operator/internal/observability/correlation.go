package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

type contextKey string

const (
	requestIDKey   contextKey = "aidlc.monitoring.requestId"
	reconcileIDKey contextKey = "aidlc.monitoring.reconcileId"
)

var safeIDPattern = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// NewID returns a random correlation identifier with the given prefix.
func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Never fail a request because randomness is unavailable; a constant
		// fallback still correlates the single log line.
		return prefix + "-fallback"
	}
	return prefix + "-" + hex.EncodeToString(b)
}

// SanitizeID removes unsafe characters from an externally supplied id.
func SanitizeID(id string) string {
	return safeIDPattern.ReplaceAllString(id, "")
}

// WithRequestID attaches a request correlation id to ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, SanitizeID(id))
}

// RequestIDFromContext returns the request id, generating one if absent.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok && v != "" {
		return v
	}
	return NewID("req")
}

// WithReconcileID attaches a reconcile correlation id to ctx.
func WithReconcileID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, reconcileIDKey, SanitizeID(id))
}

// ReconcileIDFromContext returns the reconcile id, generating one if absent.
func ReconcileIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reconcileIDKey).(string); ok && v != "" {
		return v
	}
	return NewID("rec")
}
