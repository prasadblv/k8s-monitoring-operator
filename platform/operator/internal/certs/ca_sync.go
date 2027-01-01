package certs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// DefaultOperatorConfigName is the singleton OperatorConfig that carries the
// webhook CA bundle status condition.
const DefaultOperatorConfigName = "operator-config"

// DefaultCASyncInterval is how often the CA bundle is re-checked and
// republished when the webhook configuration drifts.
const DefaultCASyncInterval = 30 * time.Second

// WebhookCABundleSyncer keeps the registered ValidatingWebhookConfiguration's
// caBundle aligned with the serving certificate's CA on issue and rotation. If
// the registration or its caBundle is missing or stale it reports a terminal
// condition (WebhookCABundle=False) and a Warning Event on OperatorConfig;
// admission remains fail-closed via failurePolicy: Fail (WF-1, BR4.3).
type WebhookCABundleSyncer struct {
	Certs              *Manager
	Publisher          *WebhookCAPublisher
	Client             client.Client
	Recorder           record.EventRecorder
	Clock              ports.Clock
	Interval           time.Duration
	OperatorConfigName string
	Log                logr.Logger
}

// Start implements manager.Runnable.
func (s *WebhookCABundleSyncer) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultCASyncInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	s.runOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.runOnce(ctx)
		}
	}
}

func (s *WebhookCABundleSyncer) runOnce(ctx context.Context) {
	if err := s.Sync(ctx); err != nil && s.Log.GetSink() != nil {
		s.Log.Error(err, "webhook caBundle synchronization failed; admission remains fail-closed")
	}
}

// Sync reloads the shared certificate bundle, checks the registered caBundle,
// republishes the serving CA set when stale or missing, and records the
// resulting condition/event. Reloading from the shared store (and additive
// publishing) means a syncer on a replica that has not yet observed a rotation
// never pins the registration to its own older process CA and never removes a
// CA another replica still serves. It returns nil once the caBundle includes
// the current serving CA set.
func (s *WebhookCABundleSyncer) Sync(ctx context.Context) error {
	if s.Certs == nil || s.Publisher == nil {
		return fmt.Errorf("webhook CA bundle syncer is missing its certificate manager or publisher")
	}
	bundle, reloadErr := s.Certs.Reload(ctx)
	if reloadErr != nil || bundle == nil || len(bundle.CAPEM) == 0 {
		ensured, ensureErr := s.Certs.Ensure(ctx)
		if ensureErr != nil {
			s.report(ctx, false, v1alpha1.ReasonWebhookCABundleMissing,
				"webhook serving certificate CA is unavailable ("+observability.Redact(ensureErr.Error())+"); admission remains fail-closed (failurePolicy: Fail)")
			return ensureErr
		}
		bundle = ensured
	}
	if err := s.Publisher.Check(ctx, bundle.CAPEM); err == nil {
		s.report(ctx, true, v1alpha1.ReasonWebhookCABundleSynced, caBundleSyncedMessage)
		return nil
	}
	if _, err := s.Publisher.Publish(ctx, bundle.CAPEM); err != nil {
		reason := v1alpha1.ReasonWebhookCABundleSyncFailed
		switch {
		case errors.Is(err, ErrWebhookConfigNotFound), errors.Is(err, ErrWebhookCABundleMissing):
			reason = v1alpha1.ReasonWebhookCABundleMissing
		case errors.Is(err, ErrWebhookCABundleStale):
			reason = v1alpha1.ReasonWebhookCABundleStale
		}
		s.report(ctx, false, reason,
			"failed to publish webhook caBundle ("+observability.Redact(err.Error())+"); admission remains fail-closed (failurePolicy: Fail)")
		return err
	}
	if err := s.Publisher.Check(ctx, bundle.CAPEM); err != nil {
		s.report(ctx, false, v1alpha1.ReasonWebhookCABundleStale,
			"webhook caBundle still does not match the serving certificate CA after update ("+observability.Redact(err.Error())+"); admission remains fail-closed")
		return err
	}
	s.report(ctx, true, v1alpha1.ReasonWebhookCABundleSynced, caBundleSyncedMessage)
	return nil
}

const caBundleSyncedMessage = "webhook registration caBundle matches the serving certificate CA"

func (s *WebhookCABundleSyncer) report(ctx context.Context, healthy bool, reason, message string) {
	if s.Client == nil {
		return
	}
	now := time.Now().UTC()
	if s.Clock != nil {
		now = s.Clock.Now().UTC()
	}
	cfg := s.operatorConfig(ctx)
	if cfg == nil {
		return
	}
	status := metav1.ConditionFalse
	eventType := corev1.EventTypeWarning
	if healthy {
		status = metav1.ConditionTrue
		eventType = corev1.EventTypeNormal
	}
	changed := s.conditionChanged(cfg, status, reason, message)
	meta.SetStatusCondition(&cfg.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionWebhookCABundle,
		Status:             status,
		Reason:             reason,
		Message:            observability.Redact(message),
		ObservedGeneration: cfg.Generation,
		LastTransitionTime: metav1.NewTime(now),
	})
	if changed {
		if err := s.Client.Status().Update(ctx, cfg); err != nil && s.Log.GetSink() != nil {
			s.Log.Error(err, "failed to record webhook CA bundle condition", "operatorConfig", cfg.Name)
		}
		if s.Recorder != nil {
			s.Recorder.Eventf(cfg, eventType, reason, "%s", observability.Redact(message))
		}
	}
}

func (s *WebhookCABundleSyncer) conditionChanged(cfg *v1alpha1.OperatorConfig, status metav1.ConditionStatus, reason, message string) bool {
	for i := range cfg.Status.Conditions {
		c := cfg.Status.Conditions[i]
		if c.Type != v1alpha1.ConditionWebhookCABundle {
			continue
		}
		return c.Status != status || c.Reason != reason || c.Message != observability.Redact(message)
	}
	return true
}

func (s *WebhookCABundleSyncer) operatorConfig(ctx context.Context) *v1alpha1.OperatorConfig {
	name := s.OperatorConfigName
	if name == "" {
		name = DefaultOperatorConfigName
	}
	cfg := &v1alpha1.OperatorConfig{}
	err := s.Client.Get(ctx, types.NamespacedName{Name: name}, cfg)
	if err == nil {
		return cfg
	}
	if !apierrors.IsNotFound(err) {
		if s.Log.GetSink() != nil {
			s.Log.Error(err, "failed to read OperatorConfig for webhook CA bundle condition", "name", name)
		}
		return nil
	}
	list := &v1alpha1.OperatorConfigList{}
	if lerr := s.Client.List(ctx, list); lerr != nil || len(list.Items) == 0 {
		return nil
	}
	return &list.Items[0]
}
