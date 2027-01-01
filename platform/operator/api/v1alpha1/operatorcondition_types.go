package v1alpha1

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition type constants. All condition types and event reasons are PascalCase
// (team code style).
const (
	ConditionReady           = "Ready"
	ConditionAvailable       = "Available"
	ConditionDegraded        = "Degraded"
	ConditionProgressing     = "Progressing"
	ConditionDiscovery       = "Discovery"
	ConditionCertificates    = "Certificates"
	ConditionAudit           = "Audit"
	ConditionWebhookCABundle = "WebhookCABundle"
)

// Common reason codes used on conditions and events.
const (
	ReasonReconciled           = "Reconciled"
	ReasonReady                = "Ready"
	ReasonValidationFailed     = "ValidationFailed"
	ReasonTransientError       = "TransientError"
	ReasonAuthorizationFailed  = "AuthorizationFailed"
	ReasonReconciliationPaused = "ReconciliationPaused"
	ReasonDegradedMode         = "DegradedMode"
	ReasonUninstallRetained    = "UninstallRetained"
	ReasonDeletionRejected     = "DeletionRejected"
	ReasonDeletionRecorded     = "DeletionRecorded"
	ReasonDeletionFailed       = "DeletionFailed"
	ReasonDeletionCompleted    = "DeletionCompleted"
	ReasonAuditWriteFailed     = "AuditWriteFailed"
	ReasonAuditRecorded        = "AuditRecorded"
	ReasonDiscoverySucceeded   = "DiscoverySucceeded"
	ReasonDiscoveryFailed      = "DiscoveryFailed"
	ReasonDiscoveryStale       = "DiscoveryStale"
	ReasonUpgradeStarted       = "UpgradeStarted"
	ReasonUpgradeCompleted     = "UpgradeCompleted"
	ReasonUpgradeFailed        = "UpgradeFailed"
	ReasonSmokeCheckPassed     = "SmokeCheckPassed"
	ReasonSmokeCheckFailed     = "SmokeCheckFailed"
	ReasonResyncComplete       = "ResyncComplete"

	ReasonWebhookCABundleMissing    = "WebhookCABundleMissing"
	ReasonWebhookCABundleStale      = "WebhookCABundleStale"
	ReasonWebhookCABundleSynced     = "WebhookCABundleSynced"
	ReasonWebhookCABundleSyncFailed = "WebhookCABundleSyncFailed"
)

// OperatorCondition is the shared condition shape used by Contracts 1, 2, 3
// and 6: required type and status; optional reason, message and
// lastTransitionTime. observedGeneration lives on the owning resource status,
// never inside a condition.
// +kubebuilder:object:generate=true
type OperatorCondition struct {
	// Type is a PascalCase condition type (for example Ready, Available, Degraded).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]*$`
	Type string `json:"type"`

	// Status is True, False or Unknown.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=True;False;Unknown
	Status metav1.ConditionStatus `json:"status"`

	// Reason is a PascalCase machine-readable reason.
	// +optional
	Reason string `json:"reason,omitempty"`

	// Message states what failed, why, and what to do next; never contains secrets.
	// +optional
	Message string `json:"message,omitempty"`

	// LastTransitionTime is when the condition last changed status.
	// +optional
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`
}

// NewCondition builds a condition with a current transition timestamp.
func NewCondition(condType string, status metav1.ConditionStatus, reason, message string, now time.Time) OperatorCondition {
	return OperatorCondition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: metav1.NewTime(now.UTC()),
	}
}

// Equal reports whether two conditions carry the same decision fields,
// ignoring the transition timestamp.
func (c OperatorCondition) Equal(other OperatorCondition) bool {
	return c.Type == other.Type && c.Status == other.Status && c.Reason == other.Reason && c.Message == other.Message
}

// IsTrue reports whether the condition has status True.
func (c OperatorCondition) IsTrue() bool {
	return c.Status == metav1.ConditionTrue
}

// SetCondition updates or appends a condition in place, preserving the
// LastTransitionTime when status has not changed. It returns true when the
// condition changed (added or status changed).
func SetCondition(conditions []OperatorCondition, cond OperatorCondition) ([]OperatorCondition, bool) {
	for i := range conditions {
		if conditions[i].Type != cond.Type {
			continue
		}
		changed := conditions[i].Status != cond.Status
		if !changed {
			// Keep the existing transition time; update reason/message only.
			cond.LastTransitionTime = conditions[i].LastTransitionTime
		}
		conditions[i] = cond
		return conditions, changed
	}
	return append(conditions, cond), true
}
