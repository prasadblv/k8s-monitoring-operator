package audit

import (
	"context"
	"time"

	"github.com/go-logr/logr"
)

// AnchorRunnable periodically seals replica segment heads under leader
// election. It implements manager.Runnable and manager.LeaderElectionRunnable.
type AnchorRunnable struct {
	Anchorer *Anchorer
	Interval time.Duration
	Log      logr.Logger
}

// NeedLeaderElection ensures only the leader-sealed anchor controller runs.
func (r *AnchorRunnable) NeedLeaderElection() bool { return true }

// Start runs the anchor loop until ctx is cancelled.
func (r *AnchorRunnable) Start(ctx context.Context) error {
	interval := r.Interval
	if interval <= 0 {
		interval = AnchorSealInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	seal := func() {
		if _, err := r.Anchorer.Seal(ctx); err != nil {
			if r.Log.GetSink() != nil {
				r.Log.Error(err, "audit anchor sealing failed; admission and deletion paths remain fail-closed")
			}
		}
	}
	seal()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			seal()
		}
	}
}
