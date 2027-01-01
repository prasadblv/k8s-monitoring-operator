package otel

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

func isNotFound(err error) bool { return apierrors.IsNotFound(err) }

// Offline broker constants (infrastructure design).
const (
	BrokerNamespace      = "monitoring-system"
	BrokerName           = "monitoring-kafka"
	BrokerServiceName    = "kafka"
	BrokerPort           = 9092
	BrokerControllerPort = 9093
	BrokerFQDN           = "kafka.monitoring-system.svc.cluster.local"
	BrokerSAName         = "monitoring-kafka"
	BrokerTLSSecret      = "monitoring-kafka-tls"
	BrokerClientSecret   = "monitoring-kafka-client-tls"
	KafkaCAConfigMap     = "monitoring-kafka-ca"
	TenancyCAConfigMap   = "monitoring-otel-tenancy-ca"
	TopicConfigMap       = "monitoring-kafka-topics"
	BrokerImage          = "registry.local/platform/monitoring-kafka@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	BrokerStorageSize    = "50Gi"
)

// TopicSpec declares one Kafka topic.
type TopicSpec struct {
	Name              string `json:"name"`
	Partitions        int32  `json:"partitions"`
	ReplicationFactor int32  `json:"replicationFactor"`
	RetentionHours    int32  `json:"retentionHours"`
}

// DefaultTopics returns the four contract channels with 3 partitions each.
func DefaultTopics() []TopicSpec {
	names := []string{TopicTelemetrySummaries, TopicEbpfProfiles, TopicCostMetrics, TopicCNICSIMetrics}
	sort.Strings(names)
	out := make([]TopicSpec, 0, len(names))
	for _, n := range names {
		out = append(out, TopicSpec{Name: n, Partitions: 3, ReplicationFactor: 1, RetentionHours: 24})
	}
	return out
}

// BrokerTopicsJSON renders the topic ConfigMap payload deterministically.
func BrokerTopicsJSON() (string, error) {
	raw, err := json.MarshalIndent(DefaultTopics(), "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// BrokerSANames returns the broker serving certificate SANs.
func BrokerSANames(namespace string) []string {
	if namespace == "" {
		namespace = BrokerNamespace
	}
	return []string{
		"kafka",
		fmt.Sprintf("kafka.%s", namespace),
		fmt.Sprintf("kafka.%s.svc", namespace),
		fmt.Sprintf("kafka.%s.svc.cluster.local", namespace),
		"kafka.svc",
		"kafka.svc.cluster.local",
	}
}

// BrokerManifests is the offline broker deployment manifest set.
type BrokerManifests struct {
	ConfigMap   *corev1.ConfigMap
	StatefulSet *appsv1.StatefulSet
	Service     *corev1.Service
	Headless    *corev1.Service
}

func brokerLabels() map[string]string {
	return map[string]string{
		LabelName:      BrokerName,
		LabelManagedBy: ManagedByValue,
	}
}

// RenderBrokerManifests renders the deterministic offline broker resources
// (single-node KRaft, 50Gi PVC, TLS 9092, pinned image).
func RenderBrokerManifests(namespace string) (*BrokerManifests, error) {
	if namespace == "" {
		namespace = BrokerNamespace
	}
	topics, err := BrokerTopicsJSON()
	if err != nil {
		return nil, err
	}
	labels := brokerLabels()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: TopicConfigMap, Namespace: namespace, Labels: labels},
		Data:       map[string]string{"topics.json": topics},
	}
	brokerResources, rerr := containerResources("500m", "1Gi", "2", "4Gi")
	if rerr != nil {
		return nil, rerr
	}
	replicas := int32(1)
	podSpec := corev1.PodSpec{
		ServiceAccountName:            "operator-core-manager",
		AutomountServiceAccountToken:  ptrBool(false),
		TerminationGracePeriodSeconds: ptrInt64(30),
		SecurityContext:               podSecurityContext(),
		Containers: []corev1.Container{{
			Name:            "broker",
			Image:           BrokerImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{
				{Name: "tls", ContainerPort: BrokerPort, Protocol: corev1.ProtocolTCP},
				{Name: "controller", ContainerPort: BrokerControllerPort, Protocol: corev1.ProtocolTCP},
			},
			SecurityContext: containerSecurityContext(),
			Resources:       brokerResources,
			VolumeMounts: []corev1.VolumeMount{
				{Name: "data", MountPath: "/var/lib/kafka/data"},
				{Name: "tls", MountPath: "/etc/kafka/tls", ReadOnly: true},
			},
			LivenessProbe:  &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(BrokerPort)}}, InitialDelaySeconds: 30, PeriodSeconds: 20},
			ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(BrokerPort)}}, InitialDelaySeconds: 10, PeriodSeconds: 10},
		}},
		Volumes: []corev1.Volume{{
			Name: "tls",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: BrokerTLSSecret, Optional: ptrBool(true)},
			},
		}},
	}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: BrokerName, Namespace: namespace, Labels: labels},
		Spec: appsv1.StatefulSetSpec{
			ServiceName:         BrokerServiceName,
			Replicas:            &replicas,
			PodManagementPolicy: appsv1.ParallelPodManagement,
			Selector:            &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "data", Labels: labels},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: brokerStorageQuantity.DeepCopy()},
					},
				},
			}},
		},
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: BrokerServiceName, Namespace: namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: labels,
			Ports: []corev1.ServicePort{
				{Name: "tls", Port: BrokerPort, TargetPort: intstr.FromInt32(BrokerPort), Protocol: corev1.ProtocolTCP},
				{Name: "controller", Port: BrokerControllerPort, TargetPort: intstr.FromInt32(BrokerControllerPort), Protocol: corev1.ProtocolTCP},
			},
		},
	}
	headless := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-headless", Namespace: namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			ClusterIP: corev1.ClusterIPNone,
			Selector:  labels,
			Ports:     []corev1.ServicePort{{Name: "tls", Port: BrokerPort, TargetPort: intstr.FromInt32(BrokerPort), Protocol: corev1.ProtocolTCP}},
		},
	}
	return &BrokerManifests{ConfigMap: cm, StatefulSet: sts, Service: svc, Headless: headless}, nil
}

// RenderExternalNameService renders the namespace-local ExternalName Service
// that maps a contract name (kafka or otel-pipeline) to the FQDN in the
// operator namespace.
func RenderExternalNameService(name, namespace, targetFQDN string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{LabelManagedBy: ManagedByValue, "monitoring.platform.io/component": "contract-alias"},
		},
		Spec: corev1.ServiceSpec{
			Type:         corev1.ServiceTypeExternalName,
			ExternalName: targetFQDN,
		},
	}
}

// KafkaCAConfigNamespaces returns the default consumer namespaces that receive
// the broker CA ConfigMap (CA only; client keys stay namespace-local).
func KafkaCAConfigNamespaces() []string {
	return []string{"monitoring-system", "ai-rag", "ebpf-profiling", "finops", "cni-csi"}
}

// SecretReader reads named Secrets with direct get (no list/watch).
type SecretReader interface {
	GetSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error)
}

// ClientSecretReader adapts client.Client to SecretReader.
type ClientSecretReader struct{ Reader client.Reader }

// GetSecret implements SecretReader.
func (r ClientSecretReader) GetSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	if r.Reader == nil {
		return nil, fmt.Errorf("secret reader is not configured")
	}
	sec := &corev1.Secret{}
	if err := r.Reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, sec); err != nil {
		return nil, err
	}
	return sec, nil
}

// KafkaCASyncer mirrors the broker CA certificate into ConfigMap
// monitoring-kafka-ca in each consumer namespace. Only the CA certificate is
// copied; private keys never cross namespaces.
type KafkaCASyncer struct {
	Client           client.Client
	SourceNS         string
	SourceSecret     string
	TargetNamespaces []string
	Clock            ports.Clock
	Interval         time.Duration
	Metrics          *Metrics
	Log              interface{ Info(string, ...interface{}) }
}

// SyncOnce reads the broker CA from the source Secret and upserts the CA
// ConfigMap in each configured namespace. Missing source Secret is a no-op
// returning an error (caller logs; status API unaffected).
func (s *KafkaCASyncer) SyncOnce(ctx context.Context) error {
	if s == nil || s.Client == nil {
		return fmt.Errorf("kafka CA syncer is not configured")
	}
	srcNS := s.SourceNS
	if srcNS == "" {
		srcNS = BrokerNamespace
	}
	srcName := s.SourceSecret
	if srcName == "" {
		srcName = BrokerTLSSecret
	}
	sec := &corev1.Secret{}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: srcNS, Name: srcName}, sec); err != nil {
		return fmt.Errorf("read broker CA Secret %s/%s: %v", srcNS, srcName, observability.Redact(err.Error()))
	}
	caPEM := sec.Data["ca.crt"]
	if len(caPEM) == 0 {
		return fmt.Errorf("broker CA Secret has no ca.crt yet")
	}
	namespaces := s.TargetNamespaces
	if len(namespaces) == 0 {
		namespaces = KafkaCAConfigNamespaces()
	}
	for _, ns := range namespaces {
		if strings.TrimSpace(ns) == "" {
			continue
		}
		cm := &corev1.ConfigMap{}
		err := s.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: KafkaCAConfigMap}, cm)
		if err != nil {
			if !isNotFound(err) {
				return fmt.Errorf("read %s in %s: %v", KafkaCAConfigMap, ns, observability.Redact(err.Error()))
			}
			cm = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      KafkaCAConfigMap,
					Namespace: ns,
					Labels: map[string]string{
						LabelManagedBy:                     ManagedByValue,
						"monitoring.platform.io/component": "kafka-ca",
					},
				},
				Data: map[string]string{},
			}
		} else if existing := cm.Labels[LabelManagedBy]; existing != "" && existing != ManagedByValue {
			return fmt.Errorf("ConfigMap %s/%s is not owned by %s", ns, KafkaCAConfigMap, ManagedByValue)
		}
		if cm.Labels == nil {
			cm.Labels = map[string]string{}
		}
		cm.Labels[LabelManagedBy] = ManagedByValue
		cm.Labels["monitoring.platform.io/component"] = "kafka-ca"
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data["ca.crt"] = string(caPEM)
		if cm.ResourceVersion == "" {
			if err := s.Client.Create(ctx, cm); err != nil {
				return fmt.Errorf("create %s in %s: %v", KafkaCAConfigMap, ns, observability.Redact(err.Error()))
			}
		} else {
			if err := s.Client.Update(ctx, cm); err != nil {
				return fmt.Errorf("update %s in %s: %v", KafkaCAConfigMap, ns, observability.Redact(err.Error()))
			}
		}
	}
	return nil
}

// Start implements manager.Runnable by syncing periodically.
func (s *KafkaCASyncer) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	_ = s.SyncOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = s.SyncOnce(ctx)
		}
	}
}

// SyncTenancyCA mirrors the U2 scope API CA (operator-webhook-tls ca.crt) into
// ConfigMap monitoring-otel-tenancy-ca in namespaces with collector workloads.
// TLS/auth failure leads callers to quarantine fail-closed.
func SyncTenancyCA(ctx context.Context, c client.Client, sourceNS string, namespaces []string) error {
	if c == nil {
		return fmt.Errorf("tenancy CA sync requires a client")
	}
	if sourceNS == "" {
		sourceNS = BrokerNamespace
	}
	sec := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: sourceNS, Name: "operator-webhook-tls"}, sec); err != nil {
		return fmt.Errorf("read tenancy CA source: %v", observability.Redact(err.Error()))
	}
	ca := sec.Data["ca.crt"]
	if len(ca) == 0 {
		return fmt.Errorf("tenancy CA source has no ca.crt yet")
	}
	for _, ns := range namespaces {
		if strings.TrimSpace(ns) == "" {
			continue
		}
		cm := &corev1.ConfigMap{}
		err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: TenancyCAConfigMap}, cm)
		if err != nil {
			if !isNotFound(err) {
				return fmt.Errorf("read %s in %s: %v", TenancyCAConfigMap, ns, observability.Redact(err.Error()))
			}
			cm = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      TenancyCAConfigMap,
					Namespace: ns,
					Labels: map[string]string{
						LabelManagedBy:                     ManagedByValue,
						"monitoring.platform.io/component": "tenancy-ca",
					},
				},
				Data: map[string]string{},
			}
		} else if existing := cm.Labels[LabelManagedBy]; existing != "" && existing != ManagedByValue {
			return fmt.Errorf("ConfigMap %s/%s is not owned by %s", ns, TenancyCAConfigMap, ManagedByValue)
		}
		if cm.Labels == nil {
			cm.Labels = map[string]string{}
		}
		cm.Labels[LabelManagedBy] = ManagedByValue
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data["ca.crt"] = string(ca)
		if cm.ResourceVersion == "" {
			if err := c.Create(ctx, cm); err != nil {
				return fmt.Errorf("create %s in %s: %v", TenancyCAConfigMap, ns, observability.Redact(err.Error()))
			}
		} else if err := c.Update(ctx, cm); err != nil {
			return fmt.Errorf("update %s in %s: %v", TenancyCAConfigMap, ns, observability.Redact(err.Error()))
		}
	}
	return nil
}
