package observability

import (
	"context"
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ErrorKind classifies an error for structured logs without leaking details.
func ErrorKind(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Timeout"
	case errors.Is(err, context.Canceled):
		return "Canceled"
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		return "Authorization"
	case apierrors.IsNotFound(err):
		return "NotFound"
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return "Conflict"
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		return "Validation"
	case apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err) || apierrors.IsServiceUnavailable(err):
		return "Transient"
	default:
		return "Unexpected"
	}
}
