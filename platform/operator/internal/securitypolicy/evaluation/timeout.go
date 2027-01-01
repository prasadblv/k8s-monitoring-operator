package evaluation

import (
	"context"
	"time"
)

// Timeout bounds from the functional spec (plan Task 4.7).
const (
	DefaultEvaluationTimeout = 5 * time.Second
	MaxEvaluationTimeout     = 30 * time.Second
	DefaultWebhookTimeout    = 10 * time.Second
	MinWebhookTimeout        = 1 * time.Second
	MaxWebhookTimeout        = 30 * time.Second
)

// WithEvaluationTimeout bounds ctx by timeout, clamping to
// [DefaultEvaluationTimeout, MaxEvaluationTimeout] when out of range.
func WithEvaluationTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = DefaultEvaluationTimeout
	}
	if timeout > MaxEvaluationTimeout {
		timeout = MaxEvaluationTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

// ClampWebhookTimeout clamps a configured webhook total timeout into
// [1s, 30s], defaulting to 10s.
func ClampWebhookTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return DefaultWebhookTimeout
	}
	if timeout < MinWebhookTimeout {
		return MinWebhookTimeout
	}
	if timeout > MaxWebhookTimeout {
		return MaxWebhookTimeout
	}
	return timeout
}
