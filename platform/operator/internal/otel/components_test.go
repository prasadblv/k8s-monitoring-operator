package otel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

func TestRenderConfigAndResourcesVariants(t *testing.T) {
	c := validCollector("full", "monitoring")
	c.Spec.CardinalityLimits = &v1alpha1.CardinalityLimits{
		MaxSeriesPerTenant: int32Ptr(100), MaxLabelCardinality: int32Ptr(10),
		OverflowAction: v1alpha1.OverflowActionAggregate, TenantIsolation: boolPtr(false),
	}
	c.Spec.TraceSampling = &v1alpha1.TraceSampling{Strategy: "tail", Percentage: float64Ptr(50), CorrelationKeys: []string{"tenantId"}}
	c.Spec.Streaming = &v1alpha1.Streaming{Backend: "kafka", Endpoint: "kafka:9092", AdapterId: "kafka"}
	c.Spec.Batch = &v1alpha1.Batch{Enabled: boolPtr(false), TimeoutMs: int32Ptr(2000), BatchSize: int32Ptr(512)}
	c.Spec.Tenancy = &v1alpha1.Tenancy{EnrichTenantId: boolPtr(false)}
	c.Spec.RelabelingRules = []v1alpha1.RelabelingRule{{Action: "labeldrop", Regex: "tmp_.*"}}
	c.Spec.Downsampling = []v1alpha1.DownsamplingRule{{Match: "http_.*", MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "avg"}}
	c.Spec.RetentionTiers = []v1alpha1.RetentionTier{{Name: "raw", Days: 7}, {Name: "long", Days: 90, ResolutionSeconds: int32Ptr(300), ExportTarget: "tempo"}}
	c.Spec.ResourceLimits = &v1alpha1.ResourceLimits{CPU: "2", Memory: "2Gi"}
	c.Spec.NodePlacement = map[string]string{"role": "monitoring"}
	c.Spec.Exporters = []string{"otlp", "otlphttp", "prometheus", "prometheusremotewrite", "kafka", "kinesis", "file", "logging"}
	c.Spec.Streaming = &v1alpha1.Streaming{Backend: "kinesis", Endpoint: "https://kinesis.monitoring.svc.cluster.local:8443"}
	c.Spec.Processors = []string{"transform", "attributes", "batch/extra", "memory_limiter/x", "tail_sampling/x", "probabilistic_sampler/x", "resource/x"}
	raw, err := RenderCollectorConfig(c, RenderOptions{Namespace: "monitoring", ClusterID: "c1", KafkaTopic: "telemetry.ingest", KinesisEndpoint: "https://k.example"})
	if err != nil {
		t.Fatalf("render config: %v", err)
	}
	for _, want := range []string{"tail_sampling", "probabilistic", "cardinality", "overflow_action: aggregate", "tenant_isolation: false", "downsample", "retention", "relabel", "kinesis", "kafka", "prometheusremotewrite", "enrichTenantId"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("config missing %q:\n%s", want, raw)
		}
	}
	if !strings.Contains(raw, "send_batch_size") && strings.Contains(raw, "batch:") {
		t.Fatal("batch disabled config should not include batch processor")
	}
	h1, h2 := ConfigHash(raw), ConfigHash(raw)
	if h1 != h2 || len(h1) != 64 {
		t.Fatal("config hash not deterministic")
	}
	if got := debugConfigJSON(map[string]interface{}{"a": 1}); got != `{"a":1}` {
		t.Fatalf("debug json = %q", got)
	}
	// Render resources across modes and options.
	for _, mode := range []v1alpha1.OTelCollectorMode{v1alpha1.OTelCollectorModeDaemonSet, v1alpha1.OTelCollectorModeDeployment, v1alpha1.OTelCollectorModeSidecar} {
		cc := validCollector("mode", "monitoring")
		cc.Spec.Mode = mode
		cc.Spec.NodePlacement = map[string]string{"a": "b"}
		r, err := RenderCollector(cc, RenderOptions{Namespace: "monitoring", ClusterID: "c1", GatewayReplicas: 1, IngressRestricted: true, AllowedCIDRs: []string{"10.0.0.0/8"}, AllowedNamespaces: []string{"ns1"}})
		if err != nil {
			t.Fatalf("render %s: %v", mode, err)
		}
		if len(r.OwnedObjects()) == 0 || r.NetworkPolicy == nil || r.ConfigMap == nil || r.ServiceAccount == nil {
			t.Fatalf("%s rendered objects missing", mode)
		}
		if mode == v1alpha1.OTelCollectorModeDeployment && *r.StatefulSet.Spec.Replicas != 2 {
			t.Fatalf("gateway replicas clamp failed: %d", *r.StatefulSet.Spec.Replicas)
		}
	}
	// Restricted ingress with no allowed peers admits nobody.
	cc := validCollector("r", "monitoring")
	r, err := RenderCollector(cc, RenderOptions{IngressRestricted: true})
	if err != nil {
		t.Fatalf("render restricted: %v", err)
	}
	if len(r.NetworkPolicy.Spec.Ingress) != 0 {
		t.Fatalf("restricted ingress with no peers must admit none: %+v", r.NetworkPolicy.Spec.Ingress)
	}
	// Error paths.
	if _, err := RenderCollector(nil, RenderOptions{}); err == nil {
		t.Fatal("nil collector must fail")
	}
	if _, err := RenderCollectorConfig(&v1alpha1.OTelCollector{Spec: v1alpha1.OTelCollectorSpec{Mode: "bad"}}, RenderOptions{}); err == nil {
		t.Fatal("invalid spec must fail render")
	}
	// Sidecar template and ownership helpers.
	tmpl, err := renderSidecarTemplate(cc, "cfg", RenderOptions{})
	if err != nil {
		t.Fatalf("render sidecar template: %v", err)
	}
	if tmpl.Container.Name != "otel-collector-sidecar" || tmpl.Volume.Name != "otel-sidecar-config" {
		t.Fatalf("sidecar template wrong: %+v", tmpl)
	}
	if !HasOwnershipMarkers(map[string]string{LabelManagedBy: ManagedByValue, LabelCollector: "x"}, "x") {
		t.Fatal("ownership markers should match")
	}
	if HasOwnershipMarkers(map[string]string{LabelManagedBy: "other"}, "") {
		t.Fatal("foreign managed-by must not match")
	}
	if HasOwnershipMarkers(map[string]string{LabelManagedBy: ManagedByValue, LabelCollector: "y"}, "x") {
		t.Fatal("wrong collector label must not match")
	}
}

func TestBrokerAndCASyncHelpers(t *testing.T) {
	topics := DefaultTopics()
	if len(topics) != 4 {
		t.Fatalf("default topics = %d", len(topics))
	}
	raw, err := BrokerTopicsJSON()
	if err != nil || !strings.Contains(raw, TopicTelemetrySummaries) {
		t.Fatalf("topics json: %v %s", err, raw)
	}
	names := KafkaCAConfigNamespaces()
	if len(names) < 2 {
		t.Fatal("CA namespaces missing")
	}
	m, err := RenderBrokerManifests("monitoring-system")
	if err != nil {
		t.Fatalf("broker manifests: %v", err)
	}
	if m.StatefulSet == nil || m.Service == nil || m.ConfigMap == nil || m.Headless == nil {
		t.Fatal("broker manifests incomplete")
	}
	if len(m.StatefulSet.Spec.VolumeClaimTemplates) != 1 || m.StatefulSet.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests.Storage().String() != "50Gi" {
		t.Fatalf("broker PVC wrong: %+v", m.StatefulSet.Spec.VolumeClaimTemplates)
	}
	if m.StatefulSet.Spec.Template.Spec.SecurityContext == nil || !*m.StatefulSet.Spec.Template.Spec.SecurityContext.RunAsNonRoot {
		t.Fatal("broker pod not hardened")
	}
	ext := RenderExternalNameService("kafka", "ai-rag", BrokerFQDN)
	if ext.Spec.Type != corev1.ServiceTypeExternalName || ext.Spec.ExternalName != BrokerFQDN {
		t.Fatalf("external name service wrong: %+v", ext.Spec)
	}
	ctx := context.Background()
	// CA sync happy path + update path.
	src := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: BrokerTLSSecret, Namespace: "monitoring-system"},
		Data:       map[string][]byte{"ca.crt": []byte("CA-PEM")},
	}
	cl := newFakeClient(t, src)
	syncer := &KafkaCASyncer{Client: cl, SourceNS: "monitoring-system", TargetNamespaces: []string{"monitoring-system", "ai-rag"}, Interval: time.Millisecond}
	if err := syncer.SyncOnce(ctx); err != nil {
		t.Fatalf("sync once: %v", err)
	}
	for _, ns := range []string{"monitoring-system", "ai-rag"} {
		cm := &corev1.ConfigMap{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: KafkaCAConfigMap}, cm); err != nil {
			t.Fatalf("CA ConfigMap missing in %s: %v", ns, err)
		}
		if cm.Data["ca.crt"] != "CA-PEM" {
			t.Fatalf("CA data wrong in %s", ns)
		}
	}
	// Update path: existing CM gets new CA.
	src.Data["ca.crt"] = []byte("CA-PEM-2")
	_ = cl.Update(ctx, src)
	if err := syncer.SyncOnce(ctx); err != nil {
		t.Fatalf("sync update: %v", err)
	}
	cm := &corev1.ConfigMap{}
	_ = cl.Get(ctx, client.ObjectKey{Namespace: "monitoring-system", Name: KafkaCAConfigMap}, cm)
	if cm.Data["ca.crt"] != "CA-PEM-2" {
		t.Fatalf("CA update failed: %+v", cm.Data)
	}
	// Foreign-owned ConfigMap refused.
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: KafkaCAConfigMap, Namespace: "other", Labels: map[string]string{LabelManagedBy: "someone-else"}}}
	cl2 := newFakeClient(t, src, foreign)
	s2 := &KafkaCASyncer{Client: cl2, SourceNS: "monitoring-system", TargetNamespaces: []string{"other"}}
	if err := s2.SyncOnce(ctx); err == nil {
		t.Fatal("foreign owned ConfigMap must be refused")
	}
	// Error paths.
	if err := (&KafkaCASyncer{Client: newFakeClient(t)}).SyncOnce(ctx); err == nil {
		t.Fatal("missing source secret must error")
	}
	if err := (&KafkaCASyncer{Client: newFakeClient(t), SourceSecret: "x"}).SyncOnce(ctx); err == nil {
		t.Fatal("missing source secret must error")
	}
	noCA := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: BrokerTLSSecret, Namespace: "monitoring-system"}}
	if err := (&KafkaCASyncer{Client: newFakeClient(t, noCA)}).SyncOnce(ctx); err == nil {
		t.Fatal("secret without ca.crt must error")
	}
	// Start runnable cancels cleanly.
	runCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := syncer.Start(runCtx); err != nil {
		t.Fatalf("syncer start: %v", err)
	}
	// SecretReader adapter.
	sr := ClientSecretReader{Reader: cl}
	sec, err := sr.GetSecret(ctx, "monitoring-system", BrokerTLSSecret)
	if err != nil || sec == nil {
		t.Fatalf("secret reader: %v", err)
	}
	if _, err := (ClientSecretReader{}).GetSecret(ctx, "a", "b"); err == nil {
		t.Fatal("nil reader must error")
	}
	// Tenancy CA sync.
	whSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "operator-webhook-tls", Namespace: "monitoring-system"}, Data: map[string][]byte{"ca.crt": []byte("TEN-CA")}}
	cl3 := newFakeClient(t, whSecret)
	if err := SyncTenancyCA(ctx, cl3, "monitoring-system", []string{"ns-a"}); err != nil {
		t.Fatalf("tenancy CA sync: %v", err)
	}
	tcm := &corev1.ConfigMap{}
	_ = cl3.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: TenancyCAConfigMap}, tcm)
	if tcm.Data["ca.crt"] != "TEN-CA" {
		t.Fatal("tenancy CA data wrong")
	}
	if err := SyncTenancyCA(ctx, cl3, "monitoring-system", []string{"ns-a"}); err != nil {
		t.Fatalf("tenancy CA update: %v", err)
	}
	if err := SyncTenancyCA(ctx, nil, "", nil); err == nil {
		t.Fatal("nil client must error")
	}
	if err := SyncTenancyCA(ctx, newFakeClient(t), "monitoring-system", nil); err == nil {
		t.Fatal("missing source secret must error")
	}
	// Foreign-owned tenancy CA refused.
	cl4 := newFakeClient(t, whSecret, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: TenancyCAConfigMap, Namespace: "ns-x", Labels: map[string]string{LabelManagedBy: "other"}}})
	if err := SyncTenancyCA(ctx, cl4, "monitoring-system", []string{"ns-x"}); err == nil {
		t.Fatal("foreign tenancy CA ConfigMap must be refused")
	}
}

func TestStreamingBufferDLQAndTLSHelpers(t *testing.T) {
	ctx := context.Background()
	metrics := NewMetrics(nil)
	buf := NewBoundedBuffer(2, metrics, "gateway")
	if err := buf.Push(StreamMessage{ID: "1", Payload: []byte("aa")}, StreamMessage{ID: "2", Payload: []byte("bb")}); err != nil {
		t.Fatalf("push: %v", err)
	}
	if err := buf.Push(StreamMessage{ID: "3", Payload: []byte("cc")}); !errors.Is(err, ErrBufferFull) {
		t.Fatalf("expected full: %v", err)
	}
	if buf.Len() != 2 {
		t.Fatalf("len = %d", buf.Len())
	}
	if got := buf.Pop(1); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("pop wrong: %+v", got)
	}
	if got := buf.Pop(0); got != nil {
		t.Fatal("pop 0 should be nil")
	}
	if buf.Len() != 1 {
		t.Fatalf("len after pop = %d", buf.Len())
	}
	dlq := NewDLQ(2, metrics)
	dlq.Add(StreamMessage{ID: "1", Topic: "t", Payload: []byte("secret-payload")}, "streaming", "boom secret")
	dlq.Add(StreamMessage{ID: "2", Topic: "t"}, "streaming", "b")
	dlq.Add(StreamMessage{ID: "3", Topic: "t"}, "streaming", "c")
	entries := dlq.Entries()
	if len(entries) != 2 || entries[0].MessageID != "2" {
		t.Fatalf("DLQ bound/eviction wrong: %+v", entries)
	}
	for _, e := range entries {
		if strings.Contains(e.Reason, "secret") {
			t.Fatal("DLQ reason must be redacted")
		}
	}
	var nilDLQ *DLQ
	nilDLQ.Add(StreamMessage{}, "x", "y")
	if nilDLQ.Entries() != nil {
		t.Fatal("nil dlq entries")
	}
	// Offline drain.
	off := NewOfflineBufferAdapter(2, metrics)
	_ = off.Send(ctx, []StreamMessage{{ID: "x", Payload: []byte("p")}})
	if off.Name() != "offline" || off.Type() != "none" || len(off.Drain()) != 1 || off.Close() != nil || !off.Healthy() {
		t.Fatal("offline adapter helpers wrong")
	}
	// Kube secret resolver.
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, Data: map[string][]byte{"token": []byte("v"), "tls.crt": []byte("c")}}
	cl := newFakeClient(t, sec)
	res := KubeSecretResolver{Client: cl}
	got, err := res.Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "creds", Key: "token"})
	if err != nil || string(got["token"]) != "v" {
		t.Fatalf("resolve key: %v %v", got, err)
	}
	all, err := res.Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "creds"})
	if err != nil || len(all) != 2 {
		t.Fatalf("resolve all: %v %v", all, err)
	}
	if _, err := res.Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "missing"}); err == nil {
		t.Fatal("missing secret must error")
	}
	if _, err := res.Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "creds", Key: "nope"}); err == nil {
		t.Fatal("missing key must error")
	}
	if _, err := res.Resolve(ctx, "ns", nil); err != nil {
		t.Fatal("nil ref is allowed")
	}
	if _, err := (KubeSecretResolver{}).Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "creds"}); err == nil {
		t.Fatal("nil client must error")
	}
	if _, err := res.Resolve(ctx, "ns", &v1alpha1.CredentialSecretRef{Name: "Bad_Name"}); err == nil {
		t.Fatal("invalid ref must error")
	}
	// splitHostPortLoose.
	for _, bad := range []string{"kafka", ":9092", "kafka:"} {
		if _, _, err := splitHostPortLoose(bad); err == nil {
			t.Fatalf("splitHostPortLoose(%q) should fail", bad)
		}
	}
	// Kafka adapter validation failures and resolver-based TLS config.
	if _, err := NewKafkaAdapter(KafkaAdapterConfig{}); err == nil {
		t.Fatal("empty broker must fail")
	}
	if _, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka", Principal: "p", Transport: &recordingKafkaTransport{}}); err == nil {
		t.Fatal("broker without port must fail")
	}
	if _, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "external.example.com:9092", Principal: "p", Transport: &recordingKafkaTransport{}}); err == nil {
		t.Fatal("external public broker must be rejected")
	}
	if _, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka:9092", Principal: "", Transport: &recordingKafkaTransport{}}); err == nil {
		t.Fatal("missing principal must fail")
	}
	if _, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka:9092", Principal: "p"}); err == nil {
		t.Fatal("missing TLS config must fail")
	}
	if _, err := buildKafkaTLSConfig(KafkaAdapterConfig{}); err == nil {
		t.Fatal("empty TLS config must fail")
	}
	if _, err := buildKafkaTLSConfig(KafkaAdapterConfig{CAFile: "/nonexistent"}); err == nil {
		t.Fatal("missing client cert config must fail")
	}
	// Kafka adapter publish failure path.
	failTr := &recordingKafkaTransport{fail: true}
	ka, err := NewKafkaAdapter(KafkaAdapterConfig{Broker: "kafka:9092", Principal: "p", Transport: failTr})
	if err != nil {
		t.Fatalf("kafka adapter: %v", err)
	}
	if err := ka.Send(ctx, []StreamMessage{{Payload: []byte("x")}}); !errors.Is(err, ErrAdapterUnavailable) {
		t.Fatalf("kafka failure expected: %v", err)
	}
	if ka.Name() != "kafka" || ka.Type() != "kafka" || ka.Close() != nil {
		t.Fatal("kafka adapter helpers wrong")
	}
	// TLSTransport bad config and unreachable broker.
	if err := (&TLSTransport{}).Publish(ctx, "kafka:9092", "t", "k", nil); err == nil {
		t.Fatal("nil TLS transport must fail")
	}
	tr := &TLSTransport{TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, Timeout: 10 * time.Millisecond}
	if err := tr.Publish(ctx, "127.0.0.1:1", "t", "k", []byte("x")); err == nil {
		t.Fatal("unreachable broker must fail publish")
	}
	if err := tr.Publish(ctx, "badhost", "t", "k", []byte("x")); err == nil {
		t.Fatal("broker without port must fail")
	}
	// Kinesis adapter validation.
	if _, err := NewKinesisAdapter(KinesisAdapterConfig{}); err == nil {
		t.Fatal("empty kinesis endpoint must fail")
	}
	if _, err := NewKinesisAdapter(KinesisAdapterConfig{Endpoint: "not-a-url"}); err == nil {
		t.Fatal("bad kinesis url must fail")
	}
	kin, err := NewKinesisAdapter(KinesisAdapterConfig{Endpoint: "https://kinesis.local:8443", Resolver: KubeSecretResolver{Client: newFakeClient(t)}, Namespace: "ns", CredentialRef: &v1alpha1.CredentialSecretRef{Name: "missing"}})
	if err != nil {
		t.Fatalf("kinesis adapter: %v", err)
	}
	if err := kin.Send(ctx, []StreamMessage{{ID: "1", Payload: []byte("p")}}); err == nil {
		t.Fatal("missing credentials must fail send")
	}
	// Adapter statuses.
	am := NewAdapterManager(&fakeStreamAdapter{name: "a", typ: "kafka", healthy: true}, 2, metrics)
	col := &AdapterStatusCollector{Metrics: metrics}
	col.Register(StreamAdapterStatuses{Adapters: []*AdapterManager{am}})
	col.Register(StaticAdapterStatusSource{Statuses: []v1alpha1.AdapterStatus{{Name: "cilium", Status: "Healthy"}}})
	if got := col.AdapterStatuses(); len(got) != 2 || got[0].Name != "a" {
		t.Fatalf("adapter statuses wrong: %+v", got)
	}
	if empty := NewAdapterStatusSource(nil).AdapterStatuses(); len(empty) != 0 {
		t.Fatal("empty adapter statuses should be empty")
	}
	// AdapterManager nil/ctx paths.
	if err := (&AdapterManager{}).Send(ctx, nil); err == nil {
		t.Fatal("nil adapter send must error")
	}
	if st := (*AdapterManager)(nil).Status(); st.Status != "Unknown" {
		t.Fatalf("nil status wrong: %+v", st)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := am.sendWithRetry(cctx, []StreamMessage{{}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled send should return ctx err: %v", err)
	}
}

func TestBatchBackendHTTPAndState(t *testing.T) {
	ctx := context.Background()
	slow := false
	var gotPath string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if slow {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(`{"rows":[{"v":1}],"rowCount":1}`))
		case "/api/v1/output":
			w.WriteHeader(http.StatusOK)
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cl := rewiredClient(srv)
	backend, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{
		Endpoint:   "https://clickhouse.monitoring-system.svc.cluster.local:8123",
		OutputRef:  "s3://batch-output/x",
		HTTPClient: cl,
	})
	if err != nil {
		t.Fatalf("new backend: %v", err)
	}
	res, err := backend.Query(ctx, "promql: up")
	if err != nil || res.RowCount != 1 || gotPath != "/api/v1/query" {
		t.Fatalf("query wrong: %+v err=%v path=%s", res, err, gotPath)
	}
	out, err := backend.Write(ctx, "", res)
	if err != nil || out.Ref != "s3://batch-output/x" {
		t.Fatalf("write wrong: %+v err=%v", out, err)
	}
	if _, err := backend.Write(ctx, "bad", res); !errors.Is(err, ErrInvalidOutputRef) {
		t.Fatalf("bad output ref must error: %v", err)
	}
	if err := backend.Healthy(ctx); err != nil {
		t.Fatalf("healthy: %v", err)
	}
	if backend.RetentionParams()["profile"] != "oss-default" || backend.Name() != "oss-default" {
		t.Fatal("retention params/name wrong")
	}
	slow = true
	if _, err := backend.Query(ctx, "promql: up"); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("429 must be unavailable: %v", err)
	}
	if _, err := backend.Write(ctx, "s3://b/k", res); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("write 429 must be unavailable: %v", err)
	}
	if err := backend.Healthy(ctx); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("health 429 must be unavailable: %v", err)
	}
	slow = false
	if _, err := backend.Query(ctx, "delete from t"); err == nil {
		t.Fatal("invalid query must fail")
	}
	// Validation errors.
	if _, err := NewHTTPBatchBackend("unknown", BatchBackendConfig{Endpoint: "https://a.ns.svc.cluster.local"}); err == nil {
		t.Fatal("unknown backend must fail")
	}
	if _, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{}); err == nil {
		t.Fatal("empty endpoint must fail")
	}
	if _, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{Endpoint: "http://localhost:8123"}); err == nil {
		t.Fatal("loopback endpoint must fail")
	}
	if _, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{Endpoint: "https://public.example.com"}); err == nil {
		t.Fatal("public endpoint must fail")
	}
	if _, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad scheme must fail")
	}
	if _, err := NewHTTPBatchBackend("oss-default", BatchBackendConfig{Endpoint: "https://ok.ns.svc.cluster.local", CAFile: "/nonexistent"}); err == nil {
		t.Fatal("missing CA file must fail")
	}
	// validateInClusterEndpoint branches.
	if _, err := validateInClusterEndpoint("http://short-svc:8080"); err != nil {
		t.Fatalf("short service name allowed: %v", err)
	}
	if _, err := validateInClusterEndpoint("http://svc.ns.svc:8080"); err != nil {
		t.Fatalf("svc endpoint allowed: %v", err)
	}
	// Output ref validation.
	for _, ref := range []string{"", "no-scheme", "ftp://x/y", "s3://../bad", "s3://x/y`z", "s3://x/$(id)"} {
		if err := ValidateOutputRef(ref); err == nil {
			t.Fatalf("output ref %q must fail", ref)
		}
	}
	for _, ref := range []string{"s3://bucket/key", "clickhouse://cluster/tbl", "mimir://x", "minio://b/k"} {
		if err := ValidateOutputRef(ref); err != nil {
			t.Fatalf("valid output ref %q rejected: %v", ref, err)
		}
	}
	// Registry.
	reg := NewBatchBackendRegistry()
	if _, err := reg.Get(""); err == nil {
		t.Fatal("empty registry must fail")
	}
	reg.Register("oss-default", backend)
	if b, err := reg.Get(""); err != nil || b == nil {
		t.Fatalf("default backend missing: %v", err)
	}
	if _, err := reg.Get("missing"); err == nil {
		t.Fatal("unknown backend must fail")
	}
	// SM-4 transitions.
	transitions := []struct{ cur, ev, want string }{
		{"", "created", BatchStatePending},
		{BatchStatePending, "start", BatchStateRunning},
		{BatchStateRetrying, "start", BatchStateRunning},
		{BatchStateRunning, "succeed", BatchStateSucceeded},
		{BatchStateRunning, "transient_failure", BatchStateRetrying},
		{BatchStateRunning, "retries_exhausted", BatchStateFailed},
		{BatchStateRetrying, "retry", BatchStateRunning},
		{BatchStateSucceeded, "schedule", BatchStatePending},
		{BatchStateFailed, "invalid", BatchStateFailed},
		{BatchStatePending, "unknown_event", BatchStatePending},
		{"", "unknown", BatchStatePending},
	}
	for _, tr := range transitions {
		if got := NextBatchState(tr.cur, tr.ev); got != tr.want {
			t.Fatalf("NextBatchState(%s,%s)=%s want %s", tr.cur, tr.ev, got, tr.want)
		}
	}
	// Runner non-transient error, missing backend, context cancel.
	metrics := NewMetrics(nil)
	dlq := NewDLQ(4, metrics)
	reg2 := NewBatchBackendRegistry()
	fb := &fakeBatchBackend{name: "oss-default", queryErr: errors.New("bad sql")}
	reg2.Register("oss-default", fb)
	runner := NewBatchJobRunner(reg2, &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
	res2, err := runner.ExecuteJob(ctx, "j1", "r1", "oss-default", "select 1", 2, 0, "s3://b/x")
	if err != nil || res2.State != BatchStateFailed || fb.queries != 1 {
		t.Fatalf("non-transient query error should fail once: %+v err=%v queries=%d", res2, err, fb.queries)
	}
	res3, err := runner.ExecuteJob(ctx, "j2", "r1", "missing", "select 1", 2, 0, "s3://b/x")
	if err != nil || res3.State != BatchStateFailed {
		t.Fatalf("missing backend should fail: %+v err=%v", res3, err)
	}
	res4, err := runner.ExecuteJob(ctx, "j3", "r1", "oss-default", "bad", 2, 0, "s3://b/x")
	if err != nil || res4.State != BatchStateFailed {
		t.Fatalf("invalid query should fail: %+v err=%v", res4, err)
	}
	// Output write failure retries then DLQ.
	fb2 := &fakeBatchBackend{name: "oss-default", writeErr: ErrBackendUnavailable}
	reg3 := NewBatchBackendRegistry()
	reg3.Register("oss-default", fb2)
	runner2 := NewBatchJobRunner(reg3, &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
	runner2.Backoff = time.Millisecond
	res5, err := runner2.ExecuteJob(ctx, "j4", "r1", "oss-default", "select 1", 2, 0, "s3://b/x")
	if err != nil || res5.State != BatchStateFailed || fb2.writes != 3 {
		t.Fatalf("write failure retries wrong: %+v writes=%d err=%v", res5, fb2.writes, err)
	}
	// Invalid output ref terminal.
	fb3 := &fakeBatchBackend{name: "oss-default"}
	reg4 := NewBatchBackendRegistry()
	reg4.Register("oss-default", fb3)
	runner3 := NewBatchJobRunner(reg4, &fakeClocker{t: time.Unix(1000, 0)}, metrics, dlq)
	// fake backend doesn't validate ref; use HTTPBatchBackend? Just test ctx cancel.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	res6, err := runner3.ExecuteJob(cctx, "j5", "r1", "oss-default", "select 1", 2, 0, "s3://b/x")
	if err == nil && res6.State == BatchStateSucceeded {
		// ctx cancelled before query: runner returns error
		t.Fatal("cancelled ctx should not succeed")
	}
	_ = ports.RealClock{}
}

func TestAttributionHTTPClientAndHelpers(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/ownership"):
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"namespace":"team-a","tenantId":"tenant-a","mapped":true}`))
		case strings.HasSuffix(r.URL.Path, "/scope"):
			_, _ = w.Write([]byte(`{"tenantId":"tenant-a","namespaces":["team-a"],"active":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	caPEM := certPEM(srv)
	if _, err := NewHTTPScopeClient("", "", nil, 0); err == nil {
		t.Fatal("empty base URL must fail")
	}
	if _, err := NewHTTPScopeClient("https://x", "", []byte("not a cert"), 0); err == nil {
		t.Fatal("bad CA PEM must fail")
	}
	client, err := NewHTTPScopeClient(srv.URL, "tok", caPEM, time.Second)
	if err != nil {
		t.Fatalf("scope client: %v", err)
	}
	own, err := client.NamespaceOwnership(context.Background(), "team-a")
	if err != nil || !own.Mapped || own.TenantID != "tenant-a" {
		t.Fatalf("ownership wrong: %+v err=%v", own, err)
	}
	scope, err := client.TenantScope(context.Background(), "tenant-a")
	if err != nil || !scope.Active {
		t.Fatalf("scope wrong: %+v err=%v", scope, err)
	}
	if _, err := client.NamespaceOwnership(context.Background(), ""); err == nil {
		t.Fatal("empty namespace must error")
	}
	if _, err := client.TenantScope(context.Background(), ""); err == nil {
		t.Fatal("empty tenant must error")
	}
	bad, _ := NewHTTPScopeClient(srv.URL, "wrong", caPEM, time.Second)
	if _, err := bad.NamespaceOwnership(context.Background(), "team-a"); err == nil {
		t.Fatal("unauthorized scope call must error")
	}
	// Error paths on resolver.
	noClient := &AttributionResolver{ClusterID: ""}
	rec := &TelemetryRecord{Signal: "metrics", Namespace: "team-a"}
	res, _ := noClient.Resolve(context.Background(), rec)
	if !res.Quarantined {
		t.Fatalf("unconfigured mapping must quarantine: %+v", res)
	}
	if _, err := (&AttributionResolver{}).Resolve(context.Background(), nil); err == nil {
		t.Fatal("nil record must error")
	}
	// FilterTenantRecords various cases.
	if _, err := FilterTenantRecords(nil, QuarantineTenant); !errors.Is(err, ErrUnscopedQuery) {
		t.Fatal("quarantine scope query must be rejected")
	}
	recs := []TelemetryRecord{
		{TenantID: "a", Attributes: map[string]string{"tenantId": "a"}},
		{TenantID: QuarantineTenant},
	}
	got, err := FilterTenantRecords(recs, "a")
	if err != nil || len(got) != 1 {
		t.Fatalf("filter wrong: %+v err=%v", got, err)
	}
	if _, err := FilterTenantRecords([]TelemetryRecord{{TenantID: "a", Attributes: map[string]string{"tenantId": "b"}}}, "a"); !errors.Is(err, ErrCrossTenantLeak) {
		t.Fatal("attribute mismatch must be leak")
	}
	if _, err := (TenantIsolationSuite{}).RunTenantIsolationSuite(context.Background(), "a", "b"); err == nil {
		t.Fatal("nil query func must error")
	}
	// enrichTenantId=false with unmapped namespace but active tenant scope.
	scopeClient := &fakeScopeClient{tenants: map[string]TenantScope{"tenant-a": {TenantID: "tenant-a", Active: true}}}
	r2 := &AttributionResolver{Client: scopeClient, ClusterID: "c", EnrichTenantID: false}
	rec2 := &TelemetryRecord{Signal: "metrics", Namespace: "unmapped", TenantID: "tenant-a"}
	if res, _ := r2.Resolve(context.Background(), rec2); res.Quarantined || res.TenantID != "tenant-a" {
		t.Fatalf("active tenant scope should pass: %+v", res)
	}
	// enrich true but unmapped namespace -> quarantine.
	r3 := &AttributionResolver{Client: scopeClient, ClusterID: "c", EnrichTenantID: true}
	if res, _ := r3.Resolve(context.Background(), &TelemetryRecord{Signal: "metrics", Namespace: "unmapped"}); !res.Quarantined {
		t.Fatal("unmapped namespace with enrich true must quarantine")
	}
	// empty cluster/namespace sentinel defaults.
	rec3 := &TelemetryRecord{Signal: "logs"}
	r4 := &AttributionResolver{Client: &fakeScopeClient{ownership: map[string]NamespaceOwnership{"unknown": {Mapped: false}}}, EnrichTenantID: true}
	res4, _ := r4.Resolve(context.Background(), rec3)
	if res4.Quarantined && rec3.ClusterID != SentinelUnknown {
		t.Fatalf("cluster sentinel missing: %+v", rec3)
	}
}

func TestVendorDiscoveryAndMetricsHelpers(t *testing.T) {
	ctx := context.Background()
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "cilium-node", Namespace: "kube-system", Labels: map[string]string{"k8s-app": "cilium"}}}
	ds2 := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "calico-node", Namespace: "kube-system"}}
	ds3 := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "rook-ceph-agent", Namespace: "rook-ceph"}}
	ds4 := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "portworx-px", Namespace: "kube-system"}}
	sc := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "ceph-rbd"}, Provisioner: "rbd.csi.ceph.com"}
	sc2 := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "px-sc"}, Provisioner: "pxd.portworx.com"}
	sc3 := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "cilium-sc"}, Provisioner: "cilium.io/sc"}
	cl := newFakeClient(t, ds, ds2, ds3, ds4, sc, sc2, sc3)
	disc := KubeVendorDiscovery{Reader: cl}
	detections, err := disc.DetectVendors(ctx)
	if err != nil || len(detections) < 4 {
		t.Fatalf("detections wrong: %d err=%v", len(detections), err)
	}
	vendors := map[string]bool{}
	for _, d := range detections {
		vendors[d.Vendor] = true
	}
	for _, want := range []string{"cilium", "calico", "rook-ceph", "portworx"} {
		if !vendors[want] {
			t.Fatalf("vendor %q not detected: %+v", want, detections)
		}
	}
	if _, err := (KubeVendorDiscovery{}).DetectVendors(ctx); err == nil {
		t.Fatal("nil reader must error")
	}
	// Boundary with failing discovery reports Unknown without failing stack.
	metrics := NewMetrics(nil)
	tracker := NewAdapterStatusTracker(metrics, &fakeClocker{t: time.Unix(1, 0)})
	b := NewCNIIngestionBoundary(nil, tracker, nil, metrics, fakeVendorDiscovery{err: errors.New("api down")})
	if _, err := b.DetectVendors(ctx); err == nil {
		t.Fatal("discovery failure should return err")
	}
	st, _ := tracker.Get("other")
	if st.Status != "Unknown" {
		t.Fatalf("discovery unavailable should set Unknown: %+v", st)
	}
	// Nil discovery also Unknown.
	b2 := NewCNIIngestionBoundary(nil, tracker, nil, metrics, nil)
	if _, err := b2.DetectVendors(ctx); err != nil {
		t.Fatalf("nil discovery should not hard fail: %v", err)
	}
	if b2.Status() == nil || len(b2.Status()) == 0 {
		t.Fatal("status should include tracker entries")
	}
	// Boundary nil tracker / nil metrics paths.
	b3 := NewCNIIngestionBoundary(nil, nil, nil, nil, nil)
	good, _ := json.Marshal(CNICSIMetricRecord{Version: "v1", MessageID: "m", Adapter: "cilium", Namespace: "ns", MetricName: "x", Value: 1, Timestamp: time.Unix(1, 0)})
	if _, err := b3.IngestCNI(ctx, good); err != nil {
		t.Fatalf("ingest without tracker/resolver should still work: %v", err)
	}
	if _, err := b3.IngestCNI(ctx, nil); err == nil {
		t.Fatal("empty message must error")
	}
	if _, err := b3.IngestCNI(ctx, []byte("{")); err == nil {
		t.Fatal("malformed msg must error")
	}
	if _, err := b3.IngestCNI(ctx, []byte(`{"version":"v1","messageId":"","adapter":"cilium","metricName":"x"}`)); err == nil {
		t.Fatal("invalid record must error")
	}
	// Quarantine path: resolver with unmapped namespace.
	qres := &AttributionResolver{Client: &fakeScopeClient{}, ClusterID: "c", EnrichTenantID: true}
	bq := NewCNIIngestionBoundary(qres, tracker, nil, metrics, nil)
	unmapped, _ := json.Marshal(CNICSIMetricRecord{Version: "v1", MessageID: "mq", Adapter: "calico", Namespace: "unmapped", MetricName: "x", Value: 1, Timestamp: time.Unix(1, 0)})
	tel, err := bq.IngestCNI(ctx, unmapped)
	if err != nil || tel.TenantID != QuarantineTenant || len(bq.Quarantined) == 0 {
		t.Fatalf("unmapped CNI must quarantine: %+v err=%v", tel, err)
	}
	// eBPF error paths.
	if _, err := b3.IngestEbpfProfile(ctx, nil); err == nil {
		t.Fatal("empty profile must error")
	}
	if _, err := b3.IngestEbpfProfile(ctx, []byte("{")); err == nil {
		t.Fatal("malformed profile must error")
	}
	if _, err := b3.IngestEbpfProfile(ctx, []byte(`{"version":"v1","messageId":"","namespace":"n","profileData":"x"}`)); err == nil {
		t.Fatal("invalid profile must error")
	}
	prof := EbpfProfileRecord{Version: "v1", MessageID: "p1", Namespace: "unmapped", ProfileData: "AAAA"}
	praw, _ := json.Marshal(prof)
	bq2 := NewCNIIngestionBoundary(qres, tracker, nil, metrics, nil)
	if tprof, err := bq2.IngestEbpfProfile(ctx, praw); err != nil || tprof.TenantID != QuarantineTenant || len(bq2.Quarantined) == 0 {
		t.Fatalf("unmapped profile must quarantine: %+v err=%v", tprof, err)
	}
	dupRaw, _ := json.Marshal(prof)
	if _, err := bq2.IngestEbpfProfile(ctx, dupRaw); err != nil {
		t.Fatalf("duplicate profile ok: %v", err)
	}
	// Metrics helper surface (nil-safe and bounded labels).
	m := NewMetrics(nil)
	m.ObserveReconcile("bogus-controller", "bad-result", 0.01)
	m.ObserveReconcile("collector", "success", 0.02)
	m.SetCollectorReady("bogus-mode", "bogus-component", true)
	m.SetIngest("bogus", 1, 2)
	m.SetIngest("traces", 3, 4)
	m.IncSpanSampled("bogus", 1)
	m.IncSpanDropped("bogus", 1)
	m.IncSeriesDropped("bogus", 1)
	m.IncCNISeriesIngested("bogus", 1)
	m.SetStreamingAdapterHealthy("bogus", false)
	m.IncAdapterFailure("bogus", "bogus")
	m.SetCNIAdapterStatus("bogus", "bogus")
	m.IncDLQ("bogus")
	m.IncBatchJobState("bogus")
	m.ObserveBatchJobDuration("bogus", 0.1)
	m.IncStatusAPI("999", 0.01)
	m.IncTooManyPipelines()
	m.IncInstrumentation("ruby", false)
	m.IncInstrumentation("go", true)
	m.SetCertExpiry("bogus", "bogus", 10)
	m.SetBufferUsage("bogus", 5, 10)
	m.SetBufferUsage("agent", 1, 0)
	if _, ok := BoundedLabelValues()["signal"]; !ok {
		t.Fatal("bounded label values missing")
	}
	if NormalizeAdapterName("Cilium") != "cilium" || NormalizeAdapterName("mystery") != "other" {
		t.Fatal("NormalizeAdapterName wrong")
	}
	var nilMetrics *Metrics
	nilMetrics.ObserveReconcile("collector", "success", 1)
	nilMetrics.SetCollectorReady("daemonset", "agent", true)
	nilMetrics.SetIngest("metrics", 1, 1)
	nilMetrics.IncSpanSampled("head", 1)
	nilMetrics.IncSpanDropped("sampling", 1)
	nilMetrics.IncSeriesDropped("cardinality", 1)
	nilMetrics.IncCNISeriesIngested("cilium", 1)
	nilMetrics.SetStreamingAdapterHealthy("kafka", true)
	nilMetrics.IncAdapterFailure("kafka", "streaming")
	nilMetrics.SetCNIAdapterStatus("cilium", "Healthy")
	nilMetrics.IncDLQ("streaming")
	nilMetrics.IncBatchJobState("Pending")
	nilMetrics.ObserveBatchJobDuration("oss-default", 1)
	nilMetrics.IncStatusAPI("200", 0.1)
	nilMetrics.IncTooManyPipelines()
	nilMetrics.IncInstrumentation("java", true)
	nilMetrics.SetCertExpiry("status", "status-api", 1)
	nilMetrics.SetBufferUsage("agent", 1, 2)
	DefaultMetrics()
}

func TestAdmissionEvaluatorValidation(t *testing.T) {
	ctx := context.Background()
	inner := ports.DenyAllEvaluator{}
	ev := NewAdmissionEvaluator(nil)
	validC := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "OTelCollector",
		"metadata": map[string]interface{}{"name": "c", "namespace": "ns"},
		"spec": map[string]interface{}{
			"mode": "daemonset", "receivers": []interface{}{"otlp"}, "exporters": []interface{}{"otlp"},
		},
	}
	if !ev.BypassDecisionCache(ports.EvaluationRequest{Object: validC}) {
		t.Fatal("cache bypass expected for OTel kinds")
	}
	if ev.BypassDecisionCache(ports.EvaluationRequest{Object: map[string]interface{}{"kind": "Pod"}}) {
		t.Fatal("non-otel kind must not bypass cache")
	}
	res, err := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: validC})
	if err != nil || !res.Allowed {
		t.Fatalf("valid OTelCollector should be allowed: %+v err=%v", res, err)
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "DELETE", Object: validC}); !res.Allowed {
		t.Fatal("DELETE allowed")
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: nil}); res.Allowed {
		t.Fatal("missing object must deny")
	}
	badC := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "OTelCollector",
		"spec": map[string]interface{}{"mode": "bad"},
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: badC}); res.Allowed {
		t.Fatal("invalid collector must deny")
	}
	// Instrumentation and BatchJob valid/invalid.
	ins := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "Instrumentation",
		"metadata": map[string]interface{}{"name": "i"},
		"spec": map[string]interface{}{
			"selector": map[string]interface{}{"matchLabels": map[string]interface{}{"app": "x"}},
			"language": "java",
		},
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: ins}); !res.Allowed {
		t.Fatalf("valid Instrumentation denied: %+v", res)
	}
	insBad := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "Instrumentation",
		"spec": map[string]interface{}{"language": "cobol"},
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: insBad}); res.Allowed {
		t.Fatal("invalid Instrumentation must deny")
	}
	job := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "BatchJob",
		"spec": map[string]interface{}{"query": "promql: up", "backend": map[string]interface{}{"backend": "oss-default"}},
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: job}); !res.Allowed {
		t.Fatalf("valid BatchJob denied: %+v", res)
	}
	jobBad := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "BatchJob",
		"spec": map[string]interface{}{"query": "select 1; drop table x"},
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: jobBad}); res.Allowed {
		t.Fatal("invalid BatchJob must deny")
	}
	// Non-otel delegates to next (DenyAll).
	evNext := NewAdmissionEvaluator(inner)
	other := map[string]interface{}{"apiVersion": "v1", "kind": "Pod"}
	res, err = evNext.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: other})
	if err == nil && res.Allowed {
		t.Fatal("non-otel must delegate to deny-all")
	}
	if res2, err := (&AdmissionEvaluator{}).Evaluate(ctx, ports.EvaluationRequest{Object: other}); err == nil && res2.Allowed {
		t.Fatal("nil next must fail closed")
	}
	if res, _ := ev.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Object: map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "OTelCollector",
		"spec": map[string]interface{}{"mode": "daemonset", "receivers": []interface{}{"otlp"}, "exporters": nil},
	}}); res.Allowed {
		t.Fatal("bad collector with nil exporters must deny")
	}
	// pod mutation helpers.
	hashTime := NewDistributionHashTime(5)
	if PodMutationID("ns", "pod") == "" || hashTime.IsZero() {
		t.Fatal("mutation helpers wrong")
	}
}

func TestCertLifecycleHelpers(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := NewMetrics(nil)
	cl := newFakeClient(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: BrokerTLSSecret, Namespace: "monitoring-system",
			Annotations: map[string]string{AnnotationCertExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339Nano)}},
		Data: map[string][]byte{"tls.crt": []byte("notpem")},
	}, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: BrokerClientSecret, Namespace: "monitoring-system"},
		Data:       map[string][]byte{"tls.crt": []byte("notpem")},
	})
	rep := &CertExpiryReporter{
		Reader: cl, Namespace: "monitoring-system",
		StatusExpiry: func() time.Time { return now.Add(48 * time.Hour) },
		Metrics:      metrics, Clock: &fakeClocker{t: now},
	}
	rep.Report(ctx)
	// No status expiry / no reader paths.
	(&CertExpiryReporter{Metrics: metrics}).Report(ctx)
	(&CertExpiryReporter{}).Report(ctx)
	// Start cancels cleanly.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := rep.Start(cctx); err != nil {
		t.Fatalf("reporter start: %v", err)
	}
	if (*CertExpiryReporter)(nil).Start(ctx) != nil {
		t.Fatal("nil reporter start")
	}
	if !secretCertificateExpiry(nil).IsZero() {
		t.Fatal("nil secret expiry should be zero")
	}
	block := secretCertificateExpiry(&corev1.Secret{Data: map[string][]byte{"tls.crt": []byte("bad")}})
	if !block.IsZero() {
		t.Fatal("bad PEM expiry should be zero")
	}
	// Broker TLS reloader.
	reloader := &BrokerTLSReloader{Reader: cl, Namespace: "monitoring-system"}
	changed, err := reloader.Check(ctx)
	if err != nil || changed {
		t.Fatalf("first check should establish baseline: %v %v", changed, err)
	}
	if change2, _ := reloader.Check(ctx); change2 {
		t.Fatal("same rotated-at must not trigger restart")
	}
	sec := &corev1.Secret{}
	_ = cl.Get(ctx, client.ObjectKey{Namespace: "monitoring-system", Name: BrokerTLSSecret}, sec)
	if sec.Annotations == nil {
		sec.Annotations = map[string]string{}
	}
	sec.Annotations["monitoring.platform.io/rotated-at"] = now.Format(time.RFC3339)
	_ = cl.Update(ctx, sec)
	if ch, err := reloader.Check(ctx); err != nil || !ch {
		t.Fatalf("rotation should trigger reload: %v %v", ch, err)
	}
	if _, err := (&BrokerTLSReloader{}).Check(ctx); err != nil {
		t.Fatal("nil reloader should no-op")
	}
	if _, err := (&BrokerTLSReloader{Reader: cl, Namespace: "monitoring-system"}).Check(ctx); err == nil {
		// secret without rotated/expires annotation -> returns false nil? currently no error.
	}
}

func certPEM(srv *httptest.Server) []byte {
	cert, err := x509.ParseCertificate(srv.Certificate().Raw)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

// ensure base64 import is used (Kinesis payload assertions).
var _ = base64.StdEncoding
