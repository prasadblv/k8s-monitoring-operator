package ports

import "time"

// Clock abstracts time for deterministic tests.
type Clock interface {
	Now() time.Time
}

// RealClock returns the current wall clock time.
type RealClock struct{}

// Now returns time.Now().UTC().
func (RealClock) Now() time.Time { return time.Now().UTC() }

// FakeClock is a settable clock for tests.
type FakeClock struct {
	Current time.Time
}

// NewFakeClock returns a FakeClock fixed at t.
func NewFakeClock(t time.Time) *FakeClock {
	return &FakeClock{Current: t.UTC()}
}

// Now returns the current fake time.
func (f *FakeClock) Now() time.Time { return f.Current }

// Advance moves the fake clock forward by d.
func (f *FakeClock) Advance(d time.Duration) { f.Current = f.Current.Add(d) }

// Set sets the fake clock to t.
func (f *FakeClock) Set(t time.Time) { f.Current = t.UTC() }

// Since returns the duration since t.
func (f *FakeClock) Since(t time.Time) time.Duration { return f.Current.Sub(t) }
