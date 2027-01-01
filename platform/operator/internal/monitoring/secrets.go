package monitoring

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Secret names, data keys, annotations and rotation cadence (SD-1, RD-5).
const (
	CredentialRotationInterval = 90 * 24 * time.Hour

	GrafanaAdminSecretPrefix      = "monitoring-stack-%s-grafana-admin"
	GrafanaAdminUserKey           = "admin-user"
	GrafanaAdminPasswordKey       = "admin-password"
	TenantProxyTokenSecretPrefix  = "monitoring-stack-%s-tenant-proxy-token"
	TenantProxyTokenKey           = "token"
	StackCASecretPrefix           = "monitoring-stack-%s-ca"
	ComponentTLSSecretPrefix      = "monitoring-stack-%s-%s-tls"
	AnnotationCredentialRotatedAt = "monitoring.platform.io/rotated-at"
	AnnotationCredentialRotatesAt = "monitoring.platform.io/rotates-at"
	AnnotationRestartedAt         = "kubectl.kubernetes.io/restartedAt"
	AnnotationAlertingConfigHash  = "monitoring.platform.io/alerting-config-hash"

	DefaultGrafanaAdminUser = "admin"
	SecretTokenBytes        = 32
)

// StackRecorder events reasons (PascalCase, SD-5/OD-2).
const (
	EventStackReady             = "StackReady"
	EventStackDegraded          = "StackDegraded"
	EventStackFailed            = "StackFailed"
	EventComponentUnavailable   = "ComponentUnavailable"
	EventAttachmentValidated    = "AttachmentValidated"
	EventAttachmentInvalid      = "AttachmentInvalid"
	EventAttachmentUnreachable  = "AttachmentUnreachable"
	EventAuthenticationFailed   = "AuthenticationFailed"
	EventGrafanaProvisioning    = "GrafanaProvisioningFailed"
	EventCatalogDrifted         = "CatalogDrifted"
	EventCatalogReconciled      = "CatalogReconciled"
	EventAlertRuleApplied       = "AlertRuleApplied"
	EventAlertRuleInvalid       = "AlertRuleInvalid"
	EventAlertmanagerConfigOK   = "AlertmanagerConfigApplied"
	EventAlertmanagerConfigFail = "AlertmanagerConfigFailed"
	EventExternalQueueSaturated = "ExternalQueueSaturated"
)

// Condition types and reasons.
const (
	ConditionReady                         = "Ready"
	ConditionAlerting                      = "Alerting"
	ConditionDiscovery                     = "Discovery"
	ConditionGrafanaProvisioning           = "GrafanaProvisioning"
	ConditionProxyIngressConfigured        = "ProxyIngressConfigured"
	ConditionAlertReceiverEgressConfigured = "AlertReceiverEgressConfigured"
	ConditionCertificates                  = "Certificates"

	ReasonValidationFailed                = "ValidationFailed"
	ReasonAuthorizationFailed             = "AuthorizationFailed"
	ReasonMimirObjectStoreMissing         = "MimirObjectStoreMissing"
	ReasonProxyIngressUnconfigured        = "ProxyIngressUnconfigured"
	ReasonAlertReceiverEgressUnconfigured = "AlertReceiverEgressUnconfigured"
	ReasonDiscoveryUnavailable            = "DiscoveryUnavailable"
	ReasonAttachReady                     = "AttachmentValidated"
	ReasonAttachInvalid                   = "AttachmentInvalid"
	ReasonAttachUnreachable               = "AttachmentUnreachable"
	ReasonAuthenticationFailed            = "AuthenticationFailed"
	ReasonTLSValidationFailed             = "TLSValidationFailed"
	ReasonSecretUnavailable               = "SecretUnavailable"
	ReasonTLSRequired                     = "TLSRequired"
	ReasonAlertRuleInvalid                = "AlertRuleInvalid"
	ReasonCatalogInvalid                  = "CatalogInvalid"
	ReasonGrafanaProvisioning             = "GrafanaProvisioningFailed"
	ReasonProxyIngress                    = "ProxyIngressUnconfigured"
	ReasonReconciled                      = "Reconciled"
	ReasonPending                         = "Pending"
	ReasonComponentReady                  = "ComponentReady"
	ReasonComponentUnavailable            = "ComponentUnavailable"
	ReasonExternalQueueSaturated          = "ExternalQueueSaturated"
	ReasonCertificatesReferenced          = "CertificatesReferenced"
)

// GrafanaAdminSecretName returns the managed Grafana admin Secret name.
func GrafanaAdminSecretName(stackName string) string {
	return fmt.Sprintf(GrafanaAdminSecretPrefix, stackName)
}

// TenantProxyTokenSecretName returns the per-stack TenantQueryProxy token
// Secret name.
func TenantProxyTokenSecretName(stackName string) string {
	return fmt.Sprintf(TenantProxyTokenSecretPrefix, stackName)
}

// StackCASecretName returns the per-stack CA Secret name.
func StackCASecretName(stackName string) string {
	return fmt.Sprintf(StackCASecretPrefix, stackName)
}

// ComponentTLSSecretName returns the leaf TLS Secret name for a component
// (prometheus, loki, tempo, grafana, alertmanager, tenant-proxy).
func ComponentTLSSecretName(stackName, component string) string {
	return fmt.Sprintf(ComponentTLSSecretPrefix, stackName, component)
}

// TLSComponents is the RD-5 component certificate set including the dedicated
// tenant-proxy leaf (R-20).
var TLSComponents = []string{"prometheus", "loki", "tempo", "grafana", "alertmanager", "tenant-proxy"}

// ComponentServiceName returns the prefixed component Service/workload name.
func ComponentServiceName(stackName, component string) string {
	return fmt.Sprintf("monitoring-stack-%s-%s", stackName, component)
}

// ComponentDNSNames returns the four prefixed in-cluster DNS SANs for a
// component (RD-5): name, name.namespace, name.namespace.svc and
// name.namespace.svc.cluster.local.
func ComponentDNSNames(stackName, namespace, component string) []string {
	name := ComponentServiceName(stackName, component)
	return []string{
		name,
		name + "." + namespace,
		name + "." + namespace + ".svc",
		name + "." + namespace + ".svc.cluster.local",
	}
}

// CertificateReference describes one Secret owned by U1 StackCertManager and
// only referenced/mounted by U3.
type CertificateReference struct {
	Component  string
	SecretName string
	SANs       []string
	Keys       []string
}

// CertificateReferences returns the per-stack CA and leaf certificate
// references with SANs (RD-5). U3 never issues certificates itself.
func CertificateReferences(stackName, namespace string) []CertificateReference {
	refs := []CertificateReference{{
		Component:  "ca",
		SecretName: StackCASecretName(stackName),
		Keys:       []string{"ca.crt"},
	}}
	for _, c := range TLSComponents {
		refs = append(refs, CertificateReference{
			Component:  c,
			SecretName: ComponentTLSSecretName(stackName, c),
			SANs:       ComponentDNSNames(stackName, namespace, c),
			Keys:       []string{"tls.crt", "tls.key", "ca.crt"},
		})
	}
	return refs
}

// StackCertManager is the U3 port into U1's internal/certs StackCertManager
// (RD-5/SD-5). U3 only references/mounts the returned Secrets; U1 owns
// issuance, rotation, SANs and CA distribution. No certificate material is
// ever stored in MonitoringStack status.
type StackCertManager interface {
	EnsureStackCertificates(ctx context.Context, stackName, namespace string, owner []metav1.OwnerReference) ([]CertificateReference, error)
}

// ReferenceOnlyStackCertManager is the default wiring until U1's
// internal/certs StackCertManager extension is wired in main. It returns the
// deterministic Secret references without issuing certificates (U1 owns
// issuance); component pods mount the referenced Secrets.
type ReferenceOnlyStackCertManager struct{}

// EnsureStackCertificates implements StackCertManager.
func (ReferenceOnlyStackCertManager) EnsureStackCertificates(_ context.Context, stackName, namespace string, _ []metav1.OwnerReference) ([]CertificateReference, error) {
	if stackName == "" || namespace == "" {
		return nil, fmt.Errorf("stack name and namespace are required for certificate references")
	}
	return CertificateReferences(stackName, namespace), nil
}

// GenerateRandomSecret returns n crypto/rand bytes encoded as base64 (44 chars
// for 32 bytes). The raw secret value is never logged.
func GenerateRandomSecret(n int) ([]byte, error) {
	if n <= 0 {
		n = SecretTokenBytes
	}
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate credential bytes: %w", err)
	}
	out := make([]byte, base64.StdEncoding.EncodedLen(len(raw)))
	base64.StdEncoding.Encode(out, raw)
	return out, nil
}

func secretLabels(stackName, component string) map[string]string {
	return map[string]string{
		LabelManagedBy: ManagedByValue,
		LabelStack:     stackName,
		LabelComponent: component,
	}
}

func mergeOwnerRefs(existing, owner []metav1.OwnerReference) []metav1.OwnerReference {
	if len(owner) == 0 {
		return existing
	}
	if len(existing) == 0 {
		return append([]metav1.OwnerReference(nil), owner...)
	}
	// Preserve existing controller reference if it matches, otherwise adopt
	// the desired reference.
	have := map[types.UID]bool{}
	for _, r := range existing {
		have[r.UID] = true
	}
	out := append([]metav1.OwnerReference(nil), existing...)
	for _, r := range owner {
		if !have[r.UID] {
			out = append(out, r)
		}
	}
	return out
}

func credentialDue(existing *corev1.Secret, key string, now time.Time, minDecodedBytes int) bool {
	if existing == nil {
		return true
	}
	val := existing.Data[key]
	if len(val) == 0 {
		return true
	}
	if decoded, err := base64.StdEncoding.DecodeString(string(val)); err != nil || len(decoded) < minDecodedBytes {
		return true
	}
	if raw := existing.Annotations[AnnotationCredentialRotatesAt]; raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil && !now.Before(t) {
			return true
		}
	}
	if raw := existing.Annotations[AnnotationCredentialRotatedAt]; raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil && now.Sub(t) >= CredentialRotationInterval {
			return true
		}
	}
	return false
}

func newCredentialSecret(namespace, stackName, name, key, component string, existing *corev1.Secret, owner []metav1.OwnerReference, now time.Time, extraUser bool) (*corev1.Secret, bool, error) {
	labels := secretLabels(stackName, component)
	if credentialDue(existing, key, now, SecretTokenBytes) {
		value, err := GenerateRandomSecret(SecretTokenBytes)
		if err != nil {
			return nil, false, err
		}
		out := &corev1.Secret{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            name,
				Namespace:       namespace,
				Labels:          labels,
				Annotations:     map[string]string{},
				OwnerReferences: mergeOwnerRefs(ownerRefsFromExisting(existing), owner),
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{key: value},
		}
		if existing != nil {
			out.ResourceVersion = existing.ResourceVersion
			for k, v := range existing.Annotations {
				out.Annotations[k] = v
			}
		}
		if extraUser {
			out.Data[GrafanaAdminUserKey] = []byte(DefaultGrafanaAdminUser)
		}
		out.Annotations[AnnotationCredentialRotatedAt] = now.UTC().Format(time.RFC3339)
		out.Annotations[AnnotationCredentialRotatesAt] = now.UTC().Add(CredentialRotationInterval).Format(time.RFC3339)
		return out, true, nil
	}
	out := existing.DeepCopy()
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	for k, v := range labels {
		out.Labels[k] = v
	}
	out.Namespace = namespace
	out.OwnerReferences = mergeOwnerRefs(out.OwnerReferences, owner)
	if extraUser {
		if out.Data == nil {
			out.Data = map[string][]byte{}
		}
		if len(out.Data[GrafanaAdminUserKey]) == 0 {
			out.Data[GrafanaAdminUserKey] = []byte(DefaultGrafanaAdminUser)
		}
	}
	return out, false, nil
}

func ownerRefsFromExisting(s *corev1.Secret) []metav1.OwnerReference {
	if s == nil {
		return nil
	}
	return s.OwnerReferences
}

// EnsureGrafanaAdminSecret ensures monitoring-stack-<stack>-grafana-admin with
// admin-user and a 32-byte random admin-password, rotating every 90 days (or
// when missing/short). It returns rotated=true when a new password was
// generated. Secret values are never returned in status/errors or logged.
func EnsureGrafanaAdminSecret(namespace, stackName string, existing *corev1.Secret, now time.Time, owner []metav1.OwnerReference) (*corev1.Secret, bool, error) {
	return newCredentialSecret(namespace, stackName, GrafanaAdminSecretName(stackName), GrafanaAdminPasswordKey, "grafana", existing, owner, now, true)
}

// EnsureTenantProxyTokenSecret ensures
// monitoring-stack-<stack>-tenant-proxy-token with a 32-byte random token,
// rotating every 90 days (or when missing/short).
func EnsureTenantProxyTokenSecret(namespace, stackName string, existing *corev1.Secret, now time.Time, owner []metav1.OwnerReference) (*corev1.Secret, bool, error) {
	return newCredentialSecret(namespace, stackName, TenantProxyTokenSecretName(stackName), TenantProxyTokenKey, "tenant-proxy", existing, owner, now, false)
}

// SecretReader reads Kubernetes Secrets (direct/uncached client in production;
// fake in tests).
type SecretReader interface {
	GetSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error)
}

// ClientSecretReader reads Secrets via a controller-runtime reader.
type ClientSecretReader struct {
	Reader client.Reader
}

// GetSecret implements SecretReader.
func (r ClientSecretReader) GetSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	if r.Reader == nil {
		return nil, fmt.Errorf("secret reader is not configured")
	}
	sec := &corev1.Secret{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, sec); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: secret %s/%s not found", ErrSecretUnavailable, namespace, name)
		}
		return nil, fmt.Errorf("get secret %s/%s: %w", namespace, name, err)
	}
	return sec, nil
}

// ErrSecretUnavailable indicates a referenced Secret or key is missing.
var ErrSecretUnavailable = errors.New("secret unavailable")

// OwnerReferenceFor builds the controller owner reference for stack children.
func OwnerReferenceFor(stackName string, uid types.UID) []metav1.OwnerReference {
	if uid == "" {
		return nil
	}
	controller := true
	block := true
	return []metav1.OwnerReference{{
		APIVersion:         "monitoring.platform.io/v1alpha1",
		Kind:               "MonitoringStack",
		Name:               stackName,
		UID:                uid,
		Controller:         &controller,
		BlockOwnerDeletion: &block,
	}}
}
