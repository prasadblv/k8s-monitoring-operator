package audit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/ports"
)

// Lease sequence coordination (plan Task 7.3): per-(tenantId, clusterId)
// Lease locks reserve sequence blocks to reduce API contention. The K8s Lease
// API is the sole coordination mechanism — there is no etcd fallback.
const (
	// SequenceLeaseNamespace is the default namespace for sequence leases.
	SequenceLeaseNamespace = "monitoring-system"
	// sequenceBlockEndAnnotation stores the last reserved sequence in a block.
	sequenceBlockEndAnnotation = "monitoring.platform.io/sequence-block-end"
	// DefaultLeaseDurationSeconds is how long a reserved block lease lives
	// before another replica may take it over.
	DefaultLeaseDurationSeconds int32 = 60
	// leaseAcquireMaxRetries bounds the acquire retry loop.
	leaseAcquireMaxRetries = 3
	// leaseAcquireBaseBackoff is the base retry backoff (exponential, with
	// conflict retries only).
	leaseAcquireBaseBackoff = 100 * time.Millisecond
)

// KubeLeaseBlockAcquirer reserves sequence blocks per (tenantID, clusterID)
// through the Kubernetes Lease API. Each replica acquires the next free block
// and hands out sequences locally; a lease whose renewTime is older than its
// leaseDurationSeconds may be taken over by another replica.
type KubeLeaseBlockAcquirer struct {
	Client               client.Client
	Namespace            string
	ReplicaID            string
	Clock                ports.Clock
	LeaseDurationSeconds int32
	// Sleep overrides the retry backoff (tests).
	Sleep func(ctx context.Context, d time.Duration)
}

// leaseName builds the Lease name for a tenant/cluster pair.
func leaseName(tenantID, clusterID string) string {
	raw := tenantID + "-" + clusterID
	if tenantID == "" {
		raw = "cluster-" + clusterID
	}
	// Lease names must be RFC 1123 subdomains; keep it short and deterministic.
	raw = strings.ToLower(strings.ReplaceAll(raw, "_", "-"))
	if len(raw) > 52 {
		raw = raw[:52]
	}
	return "sec-policy-seq-" + raw
}

// AcquireBlock reserves the next sequence block and returns its first
// sequence. Conflicts retry up to leaseAcquireMaxRetries times with
// exponential backoff.
func (a KubeLeaseBlockAcquirer) AcquireBlock(ctx context.Context, tenantID, clusterID string, blockSize int64) (int64, error) {
	if a.Client == nil {
		return 0, errors.New("lease sequence acquirer has no Kubernetes client")
	}
	if blockSize <= 0 {
		blockSize = 1000
	}
	ns := a.Namespace
	if ns == "" {
		ns = SequenceLeaseNamespace
	}
	name := leaseName(tenantID, clusterID)
	duration := a.LeaseDurationSeconds
	if duration <= 0 {
		duration = DefaultLeaseDurationSeconds
	}
	now := time.Now().UTC()
	if a.Clock != nil {
		now = a.Clock.Now().UTC()
	}
	sleep := a.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	var lastErr error
	for attempt := 0; attempt <= leaseAcquireMaxRetries; attempt++ {
		if attempt > 0 {
			sleep(ctx, leaseAcquireBaseBackoff*time.Duration(1<<uint(attempt-1)))
		}
		first, err := a.tryAcquire(ctx, ns, name, blockSize, duration, now)
		if err == nil {
			return first, nil
		}
		lastErr = err
		if !isConflict(err) {
			return 0, err
		}
	}
	return 0, fmt.Errorf("acquire sequence block after %d retries: %w", leaseAcquireMaxRetries+1, lastErr)
}

func isConflict(err error) bool {
	return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
}

func (a KubeLeaseBlockAcquirer) tryAcquire(ctx context.Context, ns, name string, blockSize int64, duration int32, now time.Time) (int64, error) {
	lease := &coordinationv1.Lease{}
	err := a.Client.Get(ctx, client.ObjectKey{Name: name, Namespace: ns}, lease)
	if apierrors.IsNotFound(err) {
		// Genesis block: sequences 1..blockSize.
		created := &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{
				Name:        name,
				Namespace:   ns,
				Annotations: map[string]string{sequenceBlockEndAnnotation: strconv.FormatInt(blockSize, 10)},
			},
			Spec: coordinationv1.LeaseSpec{
				HolderIdentity:       ptr(holderID(a.ReplicaID)),
				LeaseDurationSeconds: &duration,
				RenewTime:            &metav1.MicroTime{Time: now},
			},
		}
		if cerr := a.Client.Create(ctx, created); cerr != nil {
			return 0, cerr
		}
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	// Take over expired leases; refresh live ones we hold.
	heldByOther := lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity != holderID(a.ReplicaID)
	live := leaseLive(lease, now)
	if heldByOther && live {
		return 0, fmt.Errorf("sequence lease %s/%s is held by another replica", ns, name)
	}
	end := int64(0)
	if lease.Annotations != nil {
		end, _ = strconv.ParseInt(lease.Annotations[sequenceBlockEndAnnotation], 10, 64)
	}
	first := end + 1
	updated := lease.DeepCopy()
	if updated.Annotations == nil {
		updated.Annotations = map[string]string{}
	}
	updated.Annotations[sequenceBlockEndAnnotation] = strconv.FormatInt(end+blockSize, 10)
	updated.Spec.HolderIdentity = ptr(holderID(a.ReplicaID))
	updated.Spec.LeaseDurationSeconds = &duration
	renew := metav1.MicroTime{Time: now}
	updated.Spec.RenewTime = &renew
	if err := a.Client.Update(ctx, updated); err != nil {
		return 0, err
	}
	return first, nil
}

func leaseLive(lease *coordinationv1.Lease, now time.Time) bool {
	if lease.Spec.RenewTime == nil {
		return false
	}
	duration := int64(DefaultLeaseDurationSeconds)
	if lease.Spec.LeaseDurationSeconds != nil {
		duration = int64(*lease.Spec.LeaseDurationSeconds)
	}
	return now.Sub(lease.Spec.RenewTime.Time) < time.Duration(duration)*time.Second
}

func holderID(replicaID string) string {
	if replicaID == "" {
		return "security-policy-engine"
	}
	return replicaID
}

func ptr(s string) *string { return &s }
