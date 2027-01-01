package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/admission"
	"monitoring.platform.io/operator-core/internal/monitoring"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/otel"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func withFreshFlags(t *testing.T, args ...string) {
	t.Helper()
	oldFlags := flag.CommandLine
	oldArgs := os.Args
	flag.CommandLine = flag.NewFlagSet("manager-test", flag.ContinueOnError)
	os.Args = append([]string{"manager"}, args...)
	t.Cleanup(func() {
		flag.CommandLine = oldFlags
		os.Args = oldArgs
	})
}

func TestBuildOtelRuntimeWiresStatusSourcesAndBrokerMode(t *testing.T) {
	ctx := context.Background()
	scheme := testutil.Scheme()
	collector := &v1alpha1.OTelCollector{
		ObjectMeta: metav1.ObjectMeta{Name: "rt", Namespace: "monitoring", Generation: 1, UID: "uid-rt"},
		Spec: v1alpha1.OTelCollectorSpec{
			Mode: v1alpha1.OTelCollectorModeDaemonSet, Receivers: []string{"otlp"}, Exporters: []string{"otlp"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(collector).Build()
	metrics := otel.DefaultMetrics()
	status := &otel.AdapterStatusCollector{Metrics: metrics}
	opts := Options{OperatorNamespace: "monitoring-system", ClusterID: "cluster-1"}
	logger := logr.Discard()
	rt, err := buildOtelRuntime(opts, logger, cl, cl, metrics, status)
	if err != nil {
		t.Fatalf("buildOtelRuntime: %v", err)
	}
	if rt == nil || rt.StatusSource() == nil {
		t.Fatal("runtime/status source not wired")
	}
	if err := rt.SyncAdapters(ctx); err != nil {
		t.Fatalf("SyncAdapters: %v", err)
	}
	statuses := rt.StatusSource().AdapterStatuses()
	foundOffline := false
	for _, s := range statuses {
		if s.Name == "offline" {
			foundOffline = true
		}
	}
	if !foundOffline {
		t.Fatalf("runtime did not register live streaming adapter status: %+v", statuses)
	}
	// Offline broker mode flags/defaults parse and broker refuses missing TLS
	// material cleanly (no panic).
	withFreshFlags(t)
	parsed := parseFlags()
	if parsed.BrokerBindAddr != ":9092" || parsed.BrokerDataDir != "/var/lib/kafka/data" {
		t.Fatalf("broker flag defaults wrong: %+v", parsed)
	}
	withFreshFlags(t, "--mode=offline-broker", "--broker-bind-address=:19092")
	if got := parseFlags(); got.Mode != "offline-broker" || got.BrokerBindAddr != ":19092" {
		t.Fatalf("broker flag overrides wrong: %+v", got)
	}
	if err := runOfflineBroker(ctx, Options{BrokerTLSCert: "/nonexistent/tls.crt", BrokerTLSKey: "/nonexistent/tls.key"}, logger); err == nil {
		t.Fatal("offline broker with missing certificate must return an error")
	}
}

func TestEnvDefault(t *testing.T) {
	t.Setenv("AIDLC_TEST_ENV", "")
	if got := envDefault("AIDLC_TEST_ENV", "fallback"); got != "fallback" {
		t.Fatalf("empty env should fall back, got %q", got)
	}
	t.Setenv("AIDLC_TEST_ENV", "value")
	if got := envDefault("AIDLC_TEST_ENV", "fallback"); got != "value" {
		t.Fatalf("env should override fallback, got %q", got)
	}
}

func TestParseFlagsDefaultsAndOverrides(t *testing.T) {
	withFreshFlags(t)
	t.Setenv("POD_NAMESPACE", "custom-ns")
	t.Setenv("CLUSTER_ID", "cluster-env")
	t.Setenv("POD_NAME", "pod-env")
	opts := parseFlags()
	if opts.MetricsAddr != ":8444" || opts.WebhookAddr != ":8443" || opts.ServiceName != "operator-core" {
		t.Fatalf("unexpected default addresses: %+v", opts)
	}
	if opts.MonitoringAPIAddr != ":8446" || opts.Mode != "manager" || opts.ProxyListenAddr != ":8447" {
		t.Fatalf("unexpected monitoring/proxy defaults: %+v", opts)
	}
	if opts.OperatorNamespace != "custom-ns" || opts.ClusterID != "cluster-env" || opts.ReplicaID != "pod-env" {
		t.Fatalf("env defaults not applied: %+v", opts)
	}
	if !opts.EnableControllers || !opts.EnableWebhook || !opts.LeaderElection {
		t.Fatalf("controllers/webhook/leader election should default on: %+v", opts)
	}
	if opts.AuditRetentionDays != 90 || opts.WebhookTimeoutSeconds != 10 || opts.UseCertManager {
		t.Fatalf("unexpected defaults: %+v", opts)
	}

	withFreshFlags(t,
		"--webhook-bind-address=:9443",
		"--metrics-bind-address=:9444",
		"--enable-controllers=false",
		"--enable-webhook=false",
		"--leader-elect=false",
		"--audit-retention-days=120",
		"--webhook-timeout-seconds=15",
		"--use-cert-manager=true",
		"--operator-version=1.2.3",
		"--cluster-id=cluster-flag",
		"--replica-id=replica-flag",
		"--service-name=svc-flag",
		"--operator-namespace=ns-flag",
		"--leader-election-id=lease-flag",
		"--admission-cache-ttl=5s",
		"--audit-anchor-interval=1m",
		"--monitoring-api-bind-address=:9446",
		"--mode=tenant-query-proxy",
		"--proxy-listen-address=:9447",
		"--proxy-config=/etc/proxy/alternate.yaml",
		"--proxy-tenancy-url=https://tenancy.internal:8443",
		"--proxy-tls-cert=/certs/tls.crt",
		"--proxy-tls-key=/certs/tls.key",
	)
	opts = parseFlags()
	if opts.MonitoringAPIAddr != ":9446" || opts.Mode != "tenant-query-proxy" || opts.ProxyListenAddr != ":9447" ||
		opts.ProxyConfigPath != "/etc/proxy/alternate.yaml" || opts.ProxyTenancyURL != "https://tenancy.internal:8443" ||
		opts.ProxyTLSCert != "/certs/tls.crt" || opts.ProxyTLSKey != "/certs/tls.key" {
		t.Fatalf("monitoring/proxy overrides not applied: %+v", opts)
	}
	if opts.WebhookAddr != ":9443" || opts.MetricsAddr != ":9444" || opts.EnableControllers || opts.EnableWebhook || opts.LeaderElection {
		t.Fatalf("overrides not applied: %+v", opts)
	}
	if opts.AuditRetentionDays != 120 || opts.WebhookTimeoutSeconds != 15 || !opts.UseCertManager ||
		opts.OperatorVersion != "1.2.3" || opts.ClusterID != "cluster-flag" || opts.ReplicaID != "replica-flag" ||
		opts.ServiceName != "svc-flag" || opts.OperatorNamespace != "ns-flag" || opts.LeaderElectionID != "lease-flag" ||
		opts.AdmissionCacheTTL != 5*time.Second || opts.AuditAnchorInterval != time.Minute {
		t.Fatalf("flag overrides not reflected: %+v", opts)
	}
}

func TestBuildHandlerAndSharedMux(t *testing.T) {
	logger := observability.NewJSONLogger(io.Discard, 0)
	metrics := observability.NewMetrics(prometheus.NewRegistry())
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	audit := &testutil.FakeAuditStore{}
	opts := Options{WebhookTimeoutSeconds: 10, AdmissionCacheTTL: time.Minute, ClusterID: "cluster-1", OperatorVersion: "0.1.0-alpha.1"}
	handler := buildHandler(opts, logger, metrics, cl, audit)
	if handler == nil || handler.Timeout() != 10*time.Second {
		t.Fatalf("buildHandler returned unexpected handler: %+v", handler)
	}
	mux := sharedMux(handler)

	// Status path is served read-only from the projector.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, v1alpha1.OperatorStatusPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"operatorStatus"`) {
		t.Fatalf("status body missing operatorStatus: %s", rec.Body.String())
	}
	// Admission path rejects malformed reviews (§ fail closed).
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, v1alpha1.AdmissionPath, strings.NewReader("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed admission review = %d, want 400", rec.Code)
	}
	// Unknown path 404.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", rec.Code)
	}
}

func TestBuildCertManagerAndInternalReadiness(t *testing.T) {
	logger := observability.NewJSONLogger(io.Discard, 0)
	metrics := observability.NewMetrics(prometheus.NewRegistry())
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	opts := Options{ServiceName: "operator-core", OperatorNamespace: "monitoring-system"}
	certMgr, err := buildCertManager(opts, logger, metrics, cl, nil)
	if err != nil {
		t.Fatalf("buildCertManager: %v", err)
	}
	handler := buildHandler(opts, logger, metrics, cl, &testutil.FakeAuditStore{})
	readiness := internalReadiness(certMgr, handler, nil)
	// Certificate not yet ensured -> not ready.
	if err := readiness(context.Background()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("expected cert-not-ready error, got %v", err)
	}
	if _, err := certMgr.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := readiness(context.Background()); err != nil {
		t.Fatalf("readiness should pass after Ensure: %v", err)
	}
	// Audit unhealthy -> not ready.
	handler.Tracker().RecordAuditFailure("d-1", "audit down")
	if err := readiness(context.Background()); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Fatalf("expected audit-unhealthy error, got %v", err)
	}
	handler.Tracker().RecordAuditSuccess()
	// Cache readiness error propagates.
	readinessWithCache := internalReadiness(certMgr, handler, func(context.Context) error { return io.EOF })
	if err := readinessWithCache(context.Background()); err == nil {
		t.Fatal("expected cache readiness error")
	}
	// Cert-manager option path constructs without error.
	opts.UseCertManager = true
	if _, err := buildCertManager(opts, logger, metrics, cl, nil); err != nil {
		t.Fatalf("cert-manager cert manager: %v", err)
	}
}

func TestLeaderElectedRotationGate(t *testing.T) {
	closed := make(chan struct{})
	gate := leaderElectedRotationGate(closed)
	if gate() {
		t.Fatal("unelected replica must not be allowed to rotate")
	}
	close(closed)
	if !gate() {
		t.Fatal("elected replica must be allowed to rotate")
	}
}

func TestInternalReadinessWithNilCertManager(t *testing.T) {
	metrics := observability.NewMetrics(prometheus.NewRegistry())
	handler := admission.NewHandler(admission.Options{Metrics: metrics, Clock: ports.RealClock{}}, nil, &testutil.FakeAuditStore{})
	// A nil cert manager is not ready; readiness must report an error rather
	// than panic.
	readiness := internalReadiness(nil, handler, nil)
	if err := readiness(context.Background()); err == nil {
		t.Fatal("nil cert manager must not be ready")
	}
}

func TestRenderedProxyStartupArgsAndConfigParse(t *testing.T) {
	ctx := context.Background()
	stack := &v1alpha1.MonitoringStack{
		ObjectMeta: metav1.ObjectMeta{Name: "stack-a", Namespace: "tenant-a"},
		Spec:       v1alpha1.MonitoringStackSpec{Mode: v1alpha1.MonitoringStackModeManaged},
	}
	rendered, err := monitoring.NewStackRenderer(monitoring.DefaultOperatorSettings()).Render(ctx, stack)
	if err != nil {
		t.Fatalf("render managed stack: %v", err)
	}
	var proxy *appsv1.Deployment
	for _, d := range rendered.Deployments {
		if d.Labels[monitoring.LabelComponent] == monitoring.ComponentTenantProxy {
			proxy = d
		}
	}
	if proxy == nil {
		t.Fatal("TenantQueryProxy Deployment missing")
	}
	args := proxy.Spec.Template.Spec.Containers[0].Args
	// Feed rendered container args through the real flag parser: every flag
	// must be defined and parse cleanly in tenant-query-proxy mode.
	withFreshFlags(t, args...)
	opts := parseFlags()
	if opts.Mode != "tenant-query-proxy" || opts.ProxyListenAddr != ":8447" || opts.ProxyConfigPath != "/etc/proxy/config.yaml" {
		t.Fatalf("rendered proxy args did not parse into proxy options: %+v args=%v", opts, args)
	}
	if opts.ProxyTenancyCAFile != "/etc/proxy/tenancy-ca/ca.crt" {
		t.Fatalf("rendered proxy args must wire tenancy CA file, got %q", opts.ProxyTenancyCAFile)
	}
	// The rendered ConfigMap must expose config.yaml at the path the process reads.
	var cfgCM *corev1.ConfigMap
	for _, cm := range rendered.ConfigMaps {
		if cm.Name == monitoring.ComponentServiceName("stack-a", monitoring.ComponentTenantProxy)+"-config" {
			cfgCM = cm
		}
	}
	if cfgCM == nil {
		t.Fatal("rendered proxy config ConfigMap missing")
	}
	if len(cfgCM.Data) != 1 || cfgCM.Data["config.yaml"] == "" {
		t.Fatalf("proxy ConfigMap must expose a single config.yaml key: %+v", cfgCM.Data)
	}
	pcfg, err := parseProxyConfig([]byte(cfgCM.Data["config.yaml"]))
	if err != nil {
		t.Fatalf("parse rendered config.yaml: %v", err)
	}
	if pcfg.Mode != "managed" || pcfg.Stack != "stack-a" || pcfg.Namespace != "tenant-a" || len(pcfg.Backends) != 3 {
		t.Fatalf("parsed rendered proxy config wrong: %+v", pcfg)
	}
	if pcfg.TokenSecret != monitoring.TenantProxyTokenSecretName("stack-a") {
		t.Fatalf("parsed token secret = %q", pcfg.TokenSecret)
	}
	// Volume mount must map config.yaml to /etc/proxy/config.yaml.
	foundVolume := false
	for _, v := range proxy.Spec.Template.Spec.Volumes {
		if v.Name == "proxy-config" && v.ConfigMap != nil && v.ConfigMap.Name == cfgCM.Name {
			for _, item := range v.ConfigMap.Items {
				if item.Key == "config.yaml" && item.Path == "config.yaml" {
					foundVolume = true
				}
			}
		}
	}
	if !foundVolume {
		t.Fatal("proxy-config volume must map config.yaml key to config.yaml")
	}
	foundMount := false
	for _, m := range proxy.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == "proxy-config" && m.MountPath == "/etc/proxy" {
			foundMount = true
		}
	}
	if !foundMount {
		t.Fatal("proxy-config must be mounted at /etc/proxy")
	}
}

func TestProductionMonitoringCertManagerIssuesStackTLSSecrets(t *testing.T) {
	ctx := context.Background()
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	mgr := buildMonitoringCertManager(cl, monitoring.DefaultMetrics(), logr.Discard())
	local, ok := mgr.(*monitoring.LocalStackCertManager)
	if !ok || local == nil || local.Client == nil {
		t.Fatalf("production cert manager must be real LocalStackCertManager, got %T", mgr)
	}
	refs, err := mgr.EnsureStackCertificates(ctx, "stack-a", "tenant-a", nil)
	if err != nil {
		t.Fatalf("EnsureStackCertificates: %v", err)
	}
	wantSecrets := map[string][]string{
		"monitoring-stack-stack-a-ca":               {"ca.crt", "ca.key"},
		"monitoring-stack-stack-a-prometheus-tls":   {"tls.crt", "tls.key", "ca.crt"},
		"monitoring-stack-stack-a-loki-tls":         {"tls.crt", "tls.key", "ca.crt"},
		"monitoring-stack-stack-a-tempo-tls":        {"tls.crt", "tls.key", "ca.crt"},
		"monitoring-stack-stack-a-grafana-tls":      {"tls.crt", "tls.key", "ca.crt"},
		"monitoring-stack-stack-a-alertmanager-tls": {"tls.crt", "tls.key", "ca.crt"},
		"monitoring-stack-stack-a-tenant-proxy-tls": {"tls.crt", "tls.key", "ca.crt"},
	}
	if len(refs) != len(wantSecrets) {
		t.Fatalf("refs = %d, want %d", len(refs), len(wantSecrets))
	}
	for name, keys := range wantSecrets {
		sec := &corev1.Secret{}
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: name}, sec); err != nil {
			t.Fatalf("mounted TLS Secret %s not created by production wiring: %v", name, err)
		}
		for _, key := range keys {
			if len(sec.Data[key]) == 0 {
				t.Fatalf("Secret %s missing key %q", name, key)
			}
		}
	}
}

func TestLoadProxyTenancyTLSConfigTrustsRenderedCA(t *testing.T) {
	ctx := context.Background()
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	mgr := buildMonitoringCertManager(cl, monitoring.DefaultMetrics(), logr.Discard())
	if _, err := mgr.EnsureStackCertificates(ctx, "stack-a", "tenant-a", nil); err != nil {
		t.Fatalf("EnsureStackCertificates: %v", err)
	}
	caSecret := &corev1.Secret{}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: monitoring.StackCASecretName("stack-a")}, caSecret); err != nil {
		t.Fatalf("get stack CA: %v", err)
	}
	leafSecret := &corev1.Secret{}
	proxySecretName := monitoring.ComponentTLSSecretName("stack-a", monitoring.ComponentTenantProxy)
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "tenant-a", Name: proxySecretName}, leafSecret); err != nil {
		t.Fatalf("get proxy leaf: %v", err)
	}
	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caPath, caSecret.Data["ca.crt"], 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	tlsCfg, err := loadProxyTenancyTLSConfig(Options{ProxyTenancyCAFile: caPath}, os.ReadFile)
	if err != nil {
		t.Fatalf("loadProxyTenancyTLSConfig: %v", err)
	}
	if tlsCfg.RootCAs == nil {
		t.Fatal("proxy tenancy TLS config has no CA pool")
	}
	block, _ := pem.Decode(leafSecret.Data["tls.crt"])
	if block == nil {
		t.Fatal("decode proxy leaf PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse proxy leaf: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     tlsCfg.RootCAs,
		DNSName:   "monitoring-stack-stack-a-tenant-proxy.tenant-a.svc.cluster.local",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatalf("tenancy CA bundle does not verify tenancy-manager serving cert: %v", err)
	}
	if _, err := loadProxyTenancyTLSConfig(Options{ProxyTenancyCAFile: filepath.Join(dir, "missing.crt")}, os.ReadFile); err == nil {
		t.Fatal("missing tenancy CA file must fail")
	}
	empty := filepath.Join(dir, "empty.crt")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatalf("write empty CA: %v", err)
	}
	if _, err := loadProxyTenancyTLSConfig(Options{ProxyTenancyCAFile: empty}, os.ReadFile); err == nil {
		t.Fatal("empty tenancy CA file must fail")
	}
}

func TestTenancyCAProviderReadsOperatorWebhookCA(t *testing.T) {
	ctx := context.Background()
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "operator-webhook-tls", Namespace: "monitoring-system"},
		Data:       map[string][]byte{"ca.crt": []byte("OPERATOR-CA")},
	}
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(sec).Build()
	provider := tenancyCAProvider(cl, "monitoring-system")
	ca, err := provider(ctx)
	if err != nil || string(ca) != "OPERATOR-CA" {
		t.Fatalf("tenancyCAProvider = %q, %v", ca, err)
	}
	emptyCl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	if _, err := tenancyCAProvider(emptyCl, "monitoring-system")(ctx); err == nil {
		t.Fatal("missing operator-webhook-tls must fail")
	}
}

func TestManagerCacheOptionsTransformsWired(t *testing.T) {
	opts := managerCacheOptions()
	entryFor := func(sample client.Object) (cache.ByObject, bool) {
		for k, v := range opts.ByObject {
			if reflect.TypeOf(k) == reflect.TypeOf(sample) {
				return v, true
			}
		}
		return cache.ByObject{}, false
	}
	podEntry, ok := entryFor(&corev1.Pod{})
	if !ok || podEntry.Transform == nil {
		t.Fatalf("Pod cache transform not wired: %+v", opts.ByObject)
	}
	for _, obj := range []client.Object{&corev1.Node{}, &corev1.Namespace{}, &appsv1.Deployment{}, &appsv1.StatefulSet{}, &appsv1.DaemonSet{}} {
		entry, ok := entryFor(obj)
		if !ok || entry.Transform == nil {
			t.Fatalf("cache transform for %T not wired", obj)
		}
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", Labels: map[string]string{"app": "web"}},
		Spec:       corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "c", Image: "img"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.1"},
	}
	out, err := podEntry.Transform(pod)
	if err != nil {
		t.Fatalf("pod transform: %v", err)
	}
	got := out.(*corev1.Pod)
	if got.Spec.NodeName != "node-a" || got.Status.Phase != corev1.PodRunning || got.Labels["app"] != "web" {
		t.Fatalf("pod transform lost retained fields: %+v", got)
	}
	if len(got.Spec.Containers) != 0 || got.Status.PodIP != "" {
		t.Fatalf("pod transform retained dropped fields: %+v", got)
	}
	depEntry, _ := entryFor(&appsv1.Deployment{})
	depOut, err := depEntry.Transform(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "d"},
		Spec:       appsv1.DeploymentSpec{Paused: true},
	})
	if err != nil {
		t.Fatalf("deployment transform: %v", err)
	}
	if depOut.(*appsv1.Deployment).Spec.Paused {
		t.Fatal("deployment transform retained dropped spec fields")
	}
	// Node Ready condition and Namespace phase survive for U1 discovery.
	nodeEntry, ok := entryFor(&corev1.Node{})
	if !ok {
		t.Fatal("node entry missing")
	}
	nodeOut, err := nodeEntry.Transform(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n"},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.30"},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}},
		},
	})
	if err != nil {
		t.Fatalf("node transform: %v", err)
	}
	nodeGot := nodeOut.(*corev1.Node)
	if len(nodeGot.Status.Conditions) != 1 || nodeGot.Status.Conditions[0].Status != corev1.ConditionFalse {
		t.Fatalf("node Ready condition dropped: %+v", nodeGot.Status)
	}
	if nodeGot.Status.NodeInfo.KubeletVersion != "" {
		t.Fatal("node system info should be dropped")
	}
	nsEntry, ok := entryFor(&corev1.Namespace{})
	if !ok {
		t.Fatal("namespace entry missing")
	}
	nsOut, err := nsEntry.Transform(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns"}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}})
	if err != nil {
		t.Fatalf("namespace transform: %v", err)
	}
	if nsOut.(*corev1.Namespace).Status.Phase != corev1.NamespaceActive {
		t.Fatal("namespace phase dropped")
	}
}

func TestParseProxyConfig(t *testing.T) {
	valid := []byte(`
mode: managed
stack: stack-a
namespace: tenant-a
caSecret: monitoring-stack-stack-a-ca
tokenSecret: monitoring-stack-stack-a-tenant-proxy-token
stackCA: /etc/stack-ca/ca.crt
backend.prometheus: https://monitoring-stack-stack-a-prometheus.tenant-a.svc.cluster.local:8446
backend.loki: https://monitoring-stack-stack-a-loki.tenant-a.svc.cluster.local:8446
backend.tempo: https://monitoring-stack-stack-a-tempo.tenant-a.svc.cluster.local:8446
backend.ignored: https://example.invalid
unrelated: value
`)
	cfg, err := parseProxyConfig(valid)
	if err != nil {
		t.Fatalf("parse valid proxy config: %v", err)
	}
	if cfg.Mode != "managed" || cfg.Stack != "stack-a" || cfg.Namespace != "tenant-a" || cfg.CASecret != "monitoring-stack-stack-a-ca" {
		t.Fatalf("proxy config fields wrong: %+v", cfg)
	}
	if len(cfg.Backends) != 3 || cfg.Backends["prometheus"] == "" || cfg.Backends["loki"] == "" || cfg.Backends["tempo"] == "" {
		t.Fatalf("proxy backends wrong: %+v", cfg.Backends)
	}
	if _, has := cfg.Backends["ignored"]; has {
		t.Fatal("unknown backend must be ignored")
	}
	// Default token secret derived from stack name.
	minimal, err := parseProxyConfig([]byte("mode: attach\nstack: s1\nnamespace: n1\n"))
	if err != nil {
		t.Fatalf("minimal config: %v", err)
	}
	if minimal.TokenSecret != "monitoring-stack-s1-tenant-proxy-token" {
		t.Fatalf("default token secret = %q", minimal.TokenSecret)
	}
	// Invalid YAML / missing required fields rejected.
	if _, err := parseProxyConfig([]byte("stack: [bad")); err == nil {
		t.Fatal("invalid YAML must be rejected")
	}
	if _, err := parseProxyConfig([]byte("mode: managed\nnamespace: n1\n")); err == nil {
		t.Fatal("missing stack must be rejected")
	}
	if _, err := parseProxyConfig([]byte("mode: managed\nstack: s1\n")); err == nil {
		t.Fatal("missing namespace must be rejected")
	}
}
