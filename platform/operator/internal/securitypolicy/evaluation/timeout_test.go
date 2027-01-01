package evaluation

import (
	"context"
	"testing"
	"time"
)

// TestWithEvaluationTimeout verifies the evaluation timeout clamp: values are
// bounded to (0, MaxEvaluationTimeout] with the 5s default (BR2.5).
func TestWithEvaluationTimeout(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{"zero defaults to 5s", 0, DefaultEvaluationTimeout},
		{"negative defaults to 5s", -time.Second, DefaultEvaluationTimeout},
		{"in-range kept", 3 * time.Second, 3 * time.Second},
		{"above max clamped to 30s", time.Hour, MaxEvaluationTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := WithEvaluationTimeout(context.Background(), tc.timeout)
			defer cancel()
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("context has no deadline")
			}
			remaining := time.Until(deadline)
			if remaining > tc.want || remaining < tc.want-50*time.Millisecond {
				t.Fatalf("deadline remainder %v, want ~%v", remaining, tc.want)
			}
		})
	}
}

// TestClampWebhookTimeout verifies the webhook total timeout clamp into
// [1s, 30s] with the 10s default (plan Task 4.7).
func TestClampWebhookTimeout(t *testing.T) {
	cases := []struct {
		input    time.Duration
		expected time.Duration
	}{
		{0, DefaultWebhookTimeout},
		{-time.Second, DefaultWebhookTimeout},
		{500 * time.Millisecond, MinWebhookTimeout},
		{5 * time.Second, 5 * time.Second},
		{10 * time.Second, 10 * time.Second},
		{time.Hour, MaxWebhookTimeout},
	}
	for _, tc := range cases {
		if got := ClampWebhookTimeout(tc.input); got != tc.expected {
			t.Fatalf("ClampWebhookTimeout(%v) = %v, want %v", tc.input, got, tc.expected)
		}
	}
}