// Package controller implements U1's reconciliation controllers for
// ManagedCluster (status/conditions/events/backoff/error classification) and
// the read-only Contract 7 OperatorStatus projection.
package controller

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// ErrorClass classifies reconciliation errors (BR3.2, BR3.3, BR7.3).
type ErrorClass string

const (
	// ClassTransient errors are retried with exponential backoff capped at 5m.
	ClassTransient ErrorClass = "Transient"
	// ClassValidation is a terminal spec/validation failure.
	ClassValidation ErrorClass = "Validation"
	// ClassAuthorization is a terminal Forbidden/Unauthorized failure: log,
	// record condition/Event and do not retry indefinitely.
	ClassAuthorization ErrorClass = "Authorization"
	// ClassTerminal covers other non-retryable failures.
	ClassTerminal ErrorClass = "Terminal"
)

// String returns the class name.
func (c ErrorClass) String() string { return string(c) }

// MaxBackoff caps transient retry backoff at 5 minutes (BR3.2).
const MaxBackoff = 5 * time.Minute

// BaseBackoff is the first transient retry delay.
const BaseBackoff = 500 * time.Millisecond

// ClassifyError maps an error to an ErrorClass. Kubernetes API errors are
// classified with apierrors helpers; conflicts/unavailable/timeouts are
// transient, validation errors are terminal, Forbidden/Unauthorized are
// terminal authorization errors.
func ClassifyError(err error) ErrorClass {
	if err == nil {
		return ClassTransient
	}
	var te *TerminalError
	if errors.As(err, &te) && te.Class != "" {
		return te.Class
	}
	switch {
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return ClassAuthorization
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return ClassValidation
	case apierrors.IsNotFound(err), apierrors.IsConflict(err), apierrors.IsAlreadyExists(err),
		apierrors.IsTimeout(err), apierrors.IsServerTimeout(err), apierrors.IsTooManyRequests(err),
		apierrors.IsServiceUnavailable(err), apierrors.IsInternalError(err):
		return ClassTransient
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return ClassTransient
	case errors.Is(err, ErrValidation):
		return ClassValidation
	case errors.Is(err, ErrForbidden):
		return ClassAuthorization
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ClassTransient
	}
	// Unknown errors are handled through the same classification as transient
	// errors so they are wrapped, logged and retried with backoff — never
	// discarded or panicked.
	return ClassTransient
}

// IsTerminal reports whether the error stops indefinite requeue.
func IsTerminal(err error) bool {
	c := ClassifyError(err)
	return c == ClassValidation || c == ClassAuthorization || c == ClassTerminal
}

// Sentinel validation/forbidden errors for non-API validation paths.
var (
	ErrValidation = errors.New("validation failed")
	ErrForbidden  = errors.New("authorization failed")
)

// TerminalError wraps an error as explicitly terminal.
type TerminalError struct {
	Class ErrorClass
	Err   error
}

// Error implements error.
func (e *TerminalError) Error() string { return e.Err.Error() }

// Unwrap supports errors.Is/As.
func (e *TerminalError) Unwrap() error { return e.Err }

// Terminal wraps err with a terminal class; defaults to ClassTerminal.
func Terminal(class ErrorClass, err error) error {
	if class == ClassTransient {
		class = ClassTerminal
	}
	return &TerminalError{Class: class, Err: err}
}

// ValidationError marks a terminal validation failure.
func ValidationError(format string, args ...interface{}) error {
	return &TerminalError{Class: ClassValidation, Err: fmt.Errorf(format+": %w", append(args, ErrValidation)...)}
}

// Backoff computes exponential backoff with jitter capped at 5 minutes. base
// is the first delay; attempt is 1-based. Jitter is +/-10% (or 50% when base
// is tiny). rnd is a random source in [0,1).
func Backoff(attempt int, base time.Duration, rnd func() float64) time.Duration {
	if base <= 0 {
		base = BaseBackoff
	}
	if attempt < 1 {
		attempt = 1
	}
	// Cap the exponent so shifting never overflows.
	exp := attempt - 1
	if exp > 20 {
		exp = 20
	}
	delay := base
	for i := 0; i < exp; i++ {
		delay *= 2
		if delay >= MaxBackoff {
			delay = MaxBackoff
			break
		}
	}
	if delay > MaxBackoff {
		delay = MaxBackoff
	}
	if rnd == nil {
		rnd = rand.Float64
	}
	jitter := 0.1 * float64(delay)
	delta := time.Duration((rnd()*2 - 1) * jitter)
	delay += delta
	if delay > MaxBackoff {
		delay = MaxBackoff
	}
	if delay < 0 {
		delay = 0
	}
	return delay
}

// JitteredExponentialRateLimiter is a controller-runtime workqueue rate limiter
// combining per-item exponential backoff with jitter capped at 5 minutes.
type JitteredExponentialRateLimiter struct {
	perItem workqueue.TypedRateLimiter[reconcile.Request]
	rnd     func() float64
}

// NewRateLimiter builds the default U1 rate limiter.
func NewRateLimiter() *JitteredExponentialRateLimiter {
	return &JitteredExponentialRateLimiter{
		perItem: workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](BaseBackoff, MaxBackoff),
		rnd:     rand.Float64,
	}
}

// When returns the delay for item's next attempt.
func (l *JitteredExponentialRateLimiter) When(item reconcile.Request) time.Duration {
	d := l.perItem.When(item)
	if l.rnd == nil {
		return d
	}
	jitter := 0.1 * float64(d)
	d += time.Duration((l.rnd()*2 - 1) * jitter)
	if d > MaxBackoff {
		d = MaxBackoff
	}
	if d < 0 {
		d = 0
	}
	return d
}

// Forget clears per-item retry history.
func (l *JitteredExponentialRateLimiter) Forget(item reconcile.Request) { l.perItem.Forget(item) }

// NumRequeues returns the number of failures for item.
func (l *JitteredExponentialRateLimiter) NumRequeues(item reconcile.Request) int {
	return l.perItem.NumRequeues(item)
}
