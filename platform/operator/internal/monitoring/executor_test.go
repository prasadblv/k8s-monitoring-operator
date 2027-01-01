package monitoring

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	corecontroller "monitoring.platform.io/operator-core/internal/controller"
)

func counterValue(c prometheus.Counter) float64 {
	m := &dto.Metric{}
	if err := c.Write(m); err != nil {
		return -1
	}
	return m.GetCounter().GetValue()
}

func gaugeValue(g prometheus.Gauge) float64 {
	m := &dto.Metric{}
	if err := g.Write(m); err != nil {
		return -1
	}
	return m.GetGauge().GetValue()
}

func startExecutor(t *testing.T, opts ExecutorOptions) (*Executor, context.CancelFunc) {
	t.Helper()
	if opts.Log.GetSink() == nil {
		opts.Log = testLogger()
	}
	exec := NewExecutor(opts)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = exec.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
	})
	return exec, cancel
}

func TestExecutorRunsJobsAndDeduplicates(t *testing.T) {
	reg := prometheus.NewRegistry()
	exec, _ := startExecutor(t, ExecutorOptions{Metrics: NewMetrics(reg), Workers: 2, QueueCapacity: 16})
	var count int64
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		job := ExternalJob{
			Key:       "ns/stack-" + string(rune('a'+i)) + "/" + JobTypeComponentHealth,
			Namespace: "ns",
			StackName: "stack",
			JobType:   JobTypeComponentHealth,
			Fn: func(context.Context) error {
				atomic.AddInt64(&count, 1)
				wg.Done()
				return nil
			},
		}
		if !exec.Submit(job) {
			t.Fatalf("submit job %d rejected", i)
		}
	}
	waitWG(t, &wg, time.Second)
	if atomic.LoadInt64(&count) != 3 {
		t.Fatalf("jobs run = %d, want 3", count)
	}
	// Dedup: duplicate key while active runs once.
	var dupRuns int64
	gate := make(chan struct{})
	started := make(chan struct{})
	dupJob := ExternalJob{
		Key:       "ns/stack-dup/" + JobTypeAttachValidation,
		Namespace: "ns",
		StackName: "stack-dup",
		JobType:   JobTypeAttachValidation,
		Fn: func(context.Context) error {
			atomic.AddInt64(&dupRuns, 1)
			close(started)
			<-gate
			return nil
		},
	}
	if !exec.Submit(dupJob) {
		t.Fatal("first dup job rejected")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dup job did not start")
	}
	if !exec.Submit(dupJob) {
		t.Fatal("dedup submit should return true")
	}
	close(gate)
	waitIdle(t, exec)
	if atomic.LoadInt64(&dupRuns) != 1 {
		t.Fatalf("duplicate job ran %d times, want 1", dupRuns)
	}
	// Nil Fn rejected.
	if exec.Submit(ExternalJob{Key: "x/y/z"}) {
		t.Fatal("nil Fn must be rejected")
	}
	// Closed executor rejects without recording a drop.
	exec.mu.Lock()
	exec.closed = true
	exec.mu.Unlock()
	if exec.Submit(ExternalJob{Key: "a/b/c", Fn: func(context.Context) error { return nil }}) {
		t.Fatal("closed executor must reject")
	}
	// Metrics gauge set.
	if got := gaugeValue(exec.opts.Metrics.WorkerQueueDepth.WithLabelValues("external")); got != 0 {
		t.Fatalf("queue depth gauge = %v, want 0", got)
	}
}

func waitWG(t *testing.T, wg *sync.WaitGroup, timeout time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for jobs")
	}
}

func waitIdle(t *testing.T, exec *Executor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.WaitIdle(ctx); err != nil {
		t.Fatalf("executor did not become idle: %v", err)
	}
}

func TestExecutorQueueFullDropsAndSaturation(t *testing.T) {
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	var saturated atomic.Int32
	var lastDrops atomic.Int32
	exec := NewExecutor(ExecutorOptions{
		QueueCapacity:         1,
		Workers:               1,
		Metrics:               metrics,
		Log:                   testLogger(),
		ConsecutiveDropsAlert: 3,
		OnSaturated: func(job ExternalJob, drops int) {
			saturated.Add(1)
			lastDrops.Store(int32(drops))
		},
	})
	// No workers started: first job fills the queue, subsequent jobs drop.
	if !exec.Submit(ExternalJob{Key: "ns/a/health", Namespace: "ns", JobType: JobTypeComponentHealth, Fn: func(context.Context) error { return nil }}) {
		t.Fatal("first job should fill queue")
	}
	dropJob := ExternalJob{Key: "ns/b/attach-validation", Namespace: "ns", JobType: JobTypeAttachValidation, Fn: func(context.Context) error { return nil }}
	for i := 0; i < 4; i++ {
		if exec.Submit(dropJob) {
			t.Fatalf("drop %d: submit should be rejected when queue is full", i)
		}
	}
	if saturated.Load() != 1 {
		t.Fatalf("OnSaturated calls = %d, want 1 (after exactly 3 consecutive drops)", saturated.Load())
	}
	if lastDrops.Load() != 3 {
		t.Fatalf("consecutive drops reported = %d, want 3", lastDrops.Load())
	}
	if got := counterValue(metrics.ExternalQueueDroppedTotal.WithLabelValues(JobTypeAttachValidation)); got != 4 {
		t.Fatalf("dropped metric = %v, want 4", got)
	}
	if got := gaugeValue(metrics.ExternalQueueDepth.WithLabelValues("external")); got != 1 {
		t.Fatalf("external queue depth = %v, want 1", got)
	}
}

func TestExecutorFairnessAcrossTenantNamespaces(t *testing.T) {
	exec := NewExecutor(ExecutorOptions{
		Workers:              4,
		MaxInFlightPerTenant: 2,
		QueueCapacity:        32,
		Metrics:              testMetrics(),
		Log:                  testLogger(),
	})
	release := make(chan struct{})
	startedCh := make(chan string, 8)
	var mu sync.Mutex
	started := map[string]int{}
	var finished int64
	var wg sync.WaitGroup
	newJob := func(ns, key string) ExternalJob {
		wg.Add(1)
		return ExternalJob{
			Key:       ns + "/" + key,
			Namespace: ns,
			StackName: key,
			JobType:   JobTypeComponentHealth,
			Fn: func(ctx context.Context) error {
				mu.Lock()
				started[ns]++
				mu.Unlock()
				startedCh <- ns
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				atomic.AddInt64(&finished, 1)
				wg.Done()
				return nil
			},
		}
	}
	for i := 0; i < 4; i++ {
		if !exec.Submit(newJob("tenant-a", "a"+string(rune('1'+i)))) {
			t.Fatalf("submit A%d failed", i)
		}
	}
	for i := 0; i < 2; i++ {
		if !exec.Submit(newJob("tenant-b", "b"+string(rune('1'+i)))) {
			t.Fatalf("submit B%d failed", i)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = exec.Start(ctx) }()
	defer cancel()
	counts := map[string]int{}
	for i := 0; i < 4; i++ {
		select {
		case ns := <-startedCh:
			counts[ns]++
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for fair scheduling, started=%v", counts)
		}
	}
	mu.Lock()
	gotA := started["tenant-a"]
	gotB := started["tenant-b"]
	mu.Unlock()
	if gotA != 2 || gotB != 2 {
		t.Fatalf("fairness violated: tenant-a=%d tenant-b=%d (max 2 per tenant, round-robin)", gotA, gotB)
	}
	close(release)
	waitWG(t, &wg, 2*time.Second)
	time.Sleep(10 * time.Millisecond)
	waitIdle(t, exec)
}

func TestExecutorRetryBackoffAndTerminalErrors(t *testing.T) {
	// Transient error retries with backoff then succeeds.
	exec, _ := startExecutor(t, ExecutorOptions{
		Workers:       1,
		QueueCapacity: 8,
		BaseBackoff:   5 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Metrics:       testMetrics(),
	})
	var attempts atomic.Int32
	done := make(chan struct{})
	if !exec.Submit(ExternalJob{
		Key: "ns/retry/health", Namespace: "ns", StackName: "retry", JobType: JobTypeComponentHealth,
		Fn: func(context.Context) error {
			if attempts.Add(1) == 1 {
				return errors.New("transient failure")
			}
			close(done)
			return nil
		},
	}) {
		t.Fatal("retry job rejected")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry job did not complete")
	}
	waitIdle(t, exec)
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
	// Terminal error is not retried.
	var termAttempts atomic.Int32
	termDone := make(chan struct{})
	if !exec.Submit(ExternalJob{
		Key: "ns/term/health", Namespace: "ns", StackName: "term", JobType: JobTypeComponentHealth,
		Fn: func(context.Context) error {
			termAttempts.Add(1)
			close(termDone)
			return corecontroller.Terminal(corecontroller.ClassValidation, errors.New("invalid config"))
		},
	}) {
		t.Fatal("terminal job rejected")
	}
	select {
	case <-termDone:
	case <-time.After(time.Second):
		t.Fatal("terminal job did not run")
	}
	waitIdle(t, exec)
	if termAttempts.Load() != 1 {
		t.Fatalf("terminal job attempts = %d, want 1", termAttempts.Load())
	}
	// Panic is recovered as terminal error with no retry.
	var panics atomic.Int32
	if !exec.Submit(ExternalJob{
		Key: "ns/panic/health", Namespace: "ns", StackName: "panic", JobType: JobTypeComponentHealth,
		Fn: func(context.Context) error {
			panics.Add(1)
			panic("boom")
		},
	}) {
		t.Fatal("panic job rejected")
	}
	waitIdle(t, exec)
	if panics.Load() != 1 {
		t.Fatalf("panic job attempts = %d, want 1", panics.Load())
	}
	// Retry scheduling does not requeue after executor closed/cancelled.
	exec.mu.Lock()
	exec.closed = true
	exec.mu.Unlock()
	_ = exec.Submit(ExternalJob{Key: "x"})
}

func TestExternalBackoffAndHelpers(t *testing.T) {
	rnd := func(v float64) func() float64 { return func() float64 { return v } }
	if got := externalBackoff(1, time.Second, 5*time.Minute, rnd(0.5)); got != time.Second {
		t.Fatalf("attempt1 backoff = %v", got)
	}
	if got := externalBackoff(2, time.Second, 5*time.Minute, rnd(0.5)); got != 2*time.Second {
		t.Fatalf("attempt2 backoff = %v", got)
	}
	if got := externalBackoff(20, time.Second, 5*time.Minute, rnd(0.5)); got != 5*time.Minute {
		t.Fatalf("capped backoff = %v", got)
	}
	if got := externalBackoff(1, 0, 0, nil); got <= 0 || got > 2*time.Second {
		t.Fatalf("default backoff = %v", got)
	}
	// Extreme jitter never goes negative or over cap.
	if got := externalBackoff(1, time.Second, 5*time.Minute, rnd(0)); got != 900*time.Millisecond {
		t.Fatalf("negative jitter backoff = %v", got)
	}
	if got := externalBackoff(1, time.Second, 5*time.Minute, rnd(1)); got != 1100*time.Millisecond {
		t.Fatalf("positive jitter backoff = %v", got)
	}
	if got := externalBackoff(0, time.Second, 5*time.Minute, rnd(0.5)); got != time.Second {
		t.Fatalf("attempt floor = %v", got)
	}
	if !containsString([]string{"a", "b"}, "b") || containsString([]string{"a"}, "b") {
		t.Fatal("containsString wrong")
	}
	if isTransientJobError(corecontroller.Terminal(corecontroller.ClassValidation, errors.New("x"))) {
		t.Fatal("validation terminal error must not be transient")
	}
	if !isTransientJobError(errors.New("ambiguous")) {
		t.Fatal("unknown error classified transient should retry")
	}
}
