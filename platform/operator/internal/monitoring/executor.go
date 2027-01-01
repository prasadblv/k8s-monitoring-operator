package monitoring

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"github.com/go-logr/logr"

	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/observability"
)

// External I/O executor defaults (PD-1, SCD-1).
const (
	DefaultExternalQueueCapacity = 1024
	DefaultExternalWorkers       = 4
	DefaultMaxInFlightPerTenant  = 2
	DefaultExternalBaseBackoff   = time.Second
	DefaultExternalMaxBackoff    = 5 * time.Minute
	DefaultExternalJobTimeout    = 30 * time.Second
	DefaultConsecutiveDropsAlert = 3
)

// JobType values for the single bounded external-I/O executor.
const (
	JobTypeAttachValidation    = "attach-validation"
	JobTypeGrafanaProvisioning = "grafana-provisioning"
	JobTypeComponentHealth     = "component-health"
	JobTypeAlertingReload      = "alerting-reload"
)

// ExternalJob is a unit of external I/O work. Key must be
// <namespace>/<stackName>/<jobType>; Tenant is the namespace for round-robin
// fairness.
type ExternalJob struct {
	Key       string
	Namespace string
	StackName string
	JobType   string
	Timeout   time.Duration
	Attempt   int
	Fn        func(ctx context.Context) error
}

// ExecutorOptions configures the bounded external I/O executor.
type ExecutorOptions struct {
	QueueCapacity         int
	Workers               int
	MaxInFlightPerTenant  int
	BaseBackoff           time.Duration
	MaxBackoff            time.Duration
	ConsecutiveDropsAlert int
	Metrics               *Metrics
	Log                   logr.Logger
	OnSaturated           func(job ExternalJob, consecutiveDrops int)
	Rng                   func() float64
}

// Executor is the single bounded external-I/O job queue.
type Executor struct {
	opts ExecutorOptions

	mu              sync.Mutex
	cond            *sync.Cond
	queue           []ExternalJob
	pending         map[string]bool
	inFlightTenant  map[string]int
	consecutiveDrop map[string]int
	rr              []string // tenant round-robin order
	rrIndex         int
	closed          bool
	started         bool
	wg              sync.WaitGroup
	runCtx          context.Context
	cancel          context.CancelFunc
	timers          map[*time.Timer]struct{}
}

// NewExecutor builds an executor with defaults applied.
func NewExecutor(opts ExecutorOptions) *Executor {
	if opts.QueueCapacity <= 0 {
		opts.QueueCapacity = DefaultExternalQueueCapacity
	}
	if opts.Workers <= 0 {
		opts.Workers = DefaultExternalWorkers
	}
	if opts.MaxInFlightPerTenant <= 0 {
		opts.MaxInFlightPerTenant = DefaultMaxInFlightPerTenant
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = DefaultExternalBaseBackoff
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultExternalMaxBackoff
	}
	if opts.ConsecutiveDropsAlert <= 0 {
		opts.ConsecutiveDropsAlert = DefaultConsecutiveDropsAlert
	}
	e := &Executor{
		opts:            opts,
		pending:         map[string]bool{},
		inFlightTenant:  map[string]int{},
		consecutiveDrop: map[string]int{},
		timers:          map[*time.Timer]struct{}{},
	}
	e.cond = sync.NewCond(&e.mu)
	return e
}

// Submit enqueues a job without ever blocking. Duplicate pending keys are
// deduplicated. A full queue drops the job, records the metric and after 3
// consecutive drops invokes OnSaturated (ExternalQueueSaturated).
func (e *Executor) Submit(job ExternalJob) bool {
	if job.Fn == nil {
		return false
	}
	if job.Key == "" {
		job.Key = fmt.Sprintf("%s/%s/%s", job.Namespace, job.StackName, job.JobType)
	}
	if job.Namespace == "" {
		job.Namespace = "default"
	}
	if job.Timeout <= 0 {
		job.Timeout = DefaultExternalJobTimeout
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false
	}
	if len(e.queue) >= e.opts.QueueCapacity {
		e.mu.Unlock()
		e.recordDrop(job)
		return false
	}
	if e.pending[job.Key] {
		e.mu.Unlock()
		return true
	}
	e.pending[job.Key] = true
	e.queue = append(e.queue, job)
	e.consecutiveDrop[job.Key] = 0
	if !e.started {
		// Jobs can be queued before Start; workers pick them up on start.
	}
	if !containsString(e.rr, job.Namespace) {
		e.rr = append(e.rr, job.Namespace)
	}
	e.opts.Metrics.SetQueueDepth("external", len(e.queue))
	e.cond.Broadcast()
	e.mu.Unlock()
	return true
}

func (e *Executor) recordDrop(job ExternalJob) {
	e.opts.Metrics.IncExternalQueueDropped(job.JobType)
	e.mu.Lock()
	e.consecutiveDrop[job.Key]++
	drops := e.consecutiveDrop[job.Key]
	e.mu.Unlock()
	if drops == e.opts.ConsecutiveDropsAlert && e.opts.OnSaturated != nil {
		e.opts.OnSaturated(job, drops)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Start launches the worker goroutines and blocks until ctx is cancelled, then
// stops accepting new jobs and waits for workers.
func (e *Executor) Start(ctx context.Context) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return fmt.Errorf("external executor already started")
	}
	e.started = true
	runCtx, cancel := context.WithCancel(ctx)
	e.runCtx = runCtx
	e.cancel = cancel
	e.mu.Unlock()

	for i := 0; i < e.opts.Workers; i++ {
		e.wg.Add(1)
		go e.worker(runCtx)
	}
	<-ctx.Done()
	e.mu.Lock()
	e.closed = true
	e.cond.Broadcast()
	e.mu.Unlock()
	cancel()
	e.wg.Wait()
	return nil
}

// Next pops the next eligible job using round-robin across tenants with at
// most MaxInFlightPerTenant in-flight jobs per tenant and per-key
// serialization.
func (e *Executor) next(ctx context.Context) (ExternalJob, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for {
		if len(e.queue) == 0 {
			if e.closed || ctx.Err() != nil {
				return ExternalJob{}, false
			}
			e.cond.Wait()
			continue
		}
		// Round-robin across registered tenant order.
		picked := -1
		n := len(e.rr)
		for tried := 0; tried < n; tried++ {
			if len(e.rr) == 0 {
				break
			}
			if e.rrIndex >= len(e.rr) {
				e.rrIndex = 0
			}
			tenant := e.rr[e.rrIndex]
			e.rrIndex = (e.rrIndex + 1) % len(e.rr)
			if e.inFlightTenant[tenant] >= e.opts.MaxInFlightPerTenant {
				continue
			}
			for qi, job := range e.queue {
				if job.Namespace == tenant && e.inFlightTenant[job.Namespace+"#key:"+job.Key] == 0 {
					picked = qi
					break
				}
			}
			if picked >= 0 {
				break
			}
		}
		if picked < 0 {
			if e.closed || ctx.Err() != nil {
				return ExternalJob{}, false
			}
			e.cond.Wait()
			continue
		}
		job := e.queue[picked]
		e.queue = append(e.queue[:picked], e.queue[picked+1:]...)
		e.inFlightTenant[job.Namespace]++
		e.inFlightTenant[job.Namespace+"#key:"+job.Key] = 1
		e.opts.Metrics.SetQueueDepth("external", len(e.queue))
		return job, true
	}
}

func (e *Executor) worker(ctx context.Context) {
	defer e.wg.Done()
	for {
		job, ok := e.next(ctx)
		if !ok {
			return
		}
		e.runJob(ctx, job)
	}
}

func (e *Executor) runJob(ctx context.Context, job ExternalJob) {
	jobCtx, cancel := context.WithTimeout(ctx, job.Timeout)
	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = controller.Terminal(controller.ClassTerminal, fmt.Errorf("external job panic: %s", observability.Redact(fmt.Sprint(rec))))
			}
		}()
		return job.Fn(jobCtx)
	}()
	cancel()

	e.mu.Lock()
	delete(e.inFlightTenant, job.Namespace+"#key:"+job.Key)
	e.inFlightTenant[job.Namespace]--
	if e.inFlightTenant[job.Namespace] <= 0 {
		delete(e.inFlightTenant, job.Namespace)
	}
	if err != nil && !e.closed {
		// Retry transient/timeout errors with exponential jittered backoff.
		if !controller.IsTerminal(err) || isTransientJobError(err) {
			job.Attempt++
			delay := externalBackoff(job.Attempt, e.opts.BaseBackoff, e.opts.MaxBackoff, e.opts.Rng)
			e.scheduleRetryLocked(job, delay)
			e.cond.Broadcast()
			e.mu.Unlock()
			if e.opts.Log.GetSink() != nil {
				e.opts.Log.Error(err, "external job failed; requeued with backoff", "key", job.Key, "attempt", job.Attempt, "delayMs", delay.Milliseconds())
			}
			return
		}
	}
	delete(e.pending, job.Key)
	e.cond.Broadcast()
	e.mu.Unlock()
	if err != nil {
		if e.opts.Log.GetSink() != nil {
			e.opts.Log.Error(err, "external job failed terminally", "key", job.Key, "errorKind", controller.ClassifyError(err).String())
		}
		return
	}
	if e.opts.Log.GetSink() != nil {
		e.opts.Log.Info("external job completed", "key", job.Key, "jobType", job.JobType)
	}
}

func isTransientJobError(err error) bool {
	return controller.ClassifyError(err) == controller.ClassTransient
}

// WaitIdle blocks until no jobs are queued or in flight (tests).
func (e *Executor) WaitIdle(ctx context.Context) error {
	for {
		e.mu.Lock()
		idle := len(e.queue) == 0 && len(e.inFlightTenant) == 0 && len(e.timers) == 0
		e.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (e *Executor) scheduleRetryLocked(job ExternalJob, delay time.Duration) {
	runCtx := e.runCtx
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		e.mu.Lock()
		delete(e.timers, timer)
		e.mu.Unlock()
		if runCtx != nil && runCtx.Err() != nil {
			e.mu.Lock()
			delete(e.pending, job.Key)
			e.cond.Broadcast()
			e.mu.Unlock()
			return
		}
		// Re-enqueue as a fresh submission but preserving pending key.
		e.mu.Lock()
		if e.closed || len(e.queue) >= e.opts.QueueCapacity {
			e.mu.Unlock()
			e.opts.Metrics.IncExternalQueueDropped(job.JobType)
			e.mu.Lock()
			delete(e.pending, job.Key)
			e.cond.Broadcast()
			e.mu.Unlock()
			return
		}
		e.queue = append(e.queue, job)
		e.opts.Metrics.SetQueueDepth("external", len(e.queue))
		e.cond.Broadcast()
		e.mu.Unlock()
	})
	e.timers[timer] = struct{}{}
}

func externalBackoff(attempt int, base, max time.Duration, rnd func() float64) time.Duration {
	if base <= 0 {
		base = DefaultExternalBaseBackoff
	}
	if max <= 0 {
		max = DefaultExternalMaxBackoff
	}
	if attempt < 1 {
		attempt = 1
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= max {
			delay = max
			break
		}
	}
	if delay > max {
		delay = max
	}
	if rnd == nil {
		rnd = rand.Float64
	}
	jitter := 0.1 * float64(delay)
	delay += time.Duration((rnd()*2 - 1) * jitter)
	if delay > max {
		delay = max
	}
	if delay < 0 {
		delay = 0
	}
	return delay
}
