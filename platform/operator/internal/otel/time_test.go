package otel

import "time"

// timeRef is a shared deterministic reference time for tests.
func timeRef() time.Time { return time.Date(2026, 1, 1, 12, 34, 0, 0, time.UTC) }
