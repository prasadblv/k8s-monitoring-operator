package monitoring

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func testBool(v bool) *bool    { return &v }
func testInt32(v int32) *int32 { return &v }

func rawExtensions(ss ...string) []runtime.RawExtension {
	out := make([]runtime.RawExtension, 0, len(ss))
	for _, s := range ss {
		out = append(out, runtime.RawExtension{Raw: []byte(s)})
	}
	return out
}

func testScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = v1alpha1.AddToScheme(s)
	return s
}

func newFakeClient(objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.MonitoringStack{}, &appsv1.StatefulSet{}, &appsv1.Deployment{}).
		Build()
}

func managedStack(name, namespace string) *v1alpha1.MonitoringStack {
	return &v1alpha1.MonitoringStack{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "MonitoringStack"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  namespace,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: v1alpha1.MonitoringStackSpec{Mode: v1alpha1.MonitoringStackModeManaged},
	}
}

func attachStackWithURL(name, namespace, url string) *v1alpha1.MonitoringStack {
	return &v1alpha1.MonitoringStack{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "MonitoringStack"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  namespace,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: v1alpha1.MonitoringStackSpec{
			Mode: v1alpha1.MonitoringStackModeAttach,
			Grafana: &v1alpha1.GrafanaComponent{
				Endpoint:            url + "/grafana",
				CredentialSecretRef: &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "grafana"},
			},
			Prometheus: &v1alpha1.PrometheusComponent{
				Endpoint:            url + "/prometheus",
				CredentialSecretRef: &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "prometheus"},
			},
			Loki: &v1alpha1.LokiComponent{
				Endpoint:            url + "/loki",
				CredentialSecretRef: &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "loki"},
			},
			Tempo: &v1alpha1.TempoComponent{
				Endpoint:            url + "/tempo",
				CredentialSecretRef: &v1alpha1.SecretReference{Name: v1alpha1.MonitoringStackCredentialSecretName, Key: "tempo"},
			},
		},
	}
}

func testMetrics() *Metrics { return NewMetrics(nil) }

func testRecorder() *record.FakeRecorder { return record.NewFakeRecorder(256) }

func drainEvents(rec *record.FakeRecorder) []string {
	var out []string
	for {
		select {
		case e := <-rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

func hasEvent(events []string, substr string) bool {
	for _, e := range events {
		if len(substr) == 0 || containsFold(e, substr) {
			return true
		}
	}
	return false
}

func containsFold(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexFold(s, sub) >= 0)
}

func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// memSecretReader is an in-memory SecretReader keyed "<ns>/<name>".
type memSecretReader struct {
	mu      sync.Mutex
	secrets map[string]*corev1.Secret
	err     error
}

func newMemSecretReader(secrets ...*corev1.Secret) *memSecretReader {
	m := &memSecretReader{secrets: map[string]*corev1.Secret{}}
	for _, s := range secrets {
		m.secrets[s.Namespace+"/"+s.Name] = s
	}
	return m
}

func (m *memSecretReader) GetSecret(_ context.Context, namespace, name string) (*corev1.Secret, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	s, ok := m.secrets[namespace+"/"+name]
	if !ok {
		return nil, fmt.Errorf("%w: secret %s/%s not found", ErrSecretUnavailable, namespace, name)
	}
	return s.DeepCopy(), nil
}

func attachCredentialSecret(namespace string, caPEM []byte, tokens map[string]string) *corev1.Secret {
	data := map[string][]byte{}
	for k, v := range tokens {
		data[k] = []byte(v)
	}
	if len(caPEM) > 0 {
		data["ca.crt"] = caPEM
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.MonitoringStackCredentialSecretName, Namespace: namespace},
		Data:       data,
	}
}

func newAttachTLSServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, []byte) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if _, err := x509.ParseCertificate(srv.Certificate().Raw); err != nil {
		t.Fatalf("parse test server certificate: %v", err)
	}
	return srv, caPEM
}

// fakeGrafanaClient is an in-memory GrafanaClient.
type fakeGrafanaClient struct {
	mu          sync.Mutex
	datasources map[string]GrafanaDatasource
	dashboards  map[string]GrafanaDashboard
	folders     map[string]bool
	listErr     error
	upsertErr   error
	folderErr   error
	deleteErr   error
	upserts     int
	deletes     int
}

func newFakeGrafanaClient() *fakeGrafanaClient {
	return &fakeGrafanaClient{
		datasources: map[string]GrafanaDatasource{},
		dashboards:  map[string]GrafanaDashboard{},
		folders:     map[string]bool{},
	}
}

func (f *fakeGrafanaClient) ListDatasources(context.Context) ([]GrafanaDatasource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]GrafanaDatasource, 0, len(f.datasources))
	for _, ds := range f.datasources {
		out = append(out, ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeGrafanaClient) UpsertDatasource(_ context.Context, ds GrafanaDatasource) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.upsertErr != nil {
		return f.upsertErr
	}
	key := ds.Name
	ds.Managed = true
	f.datasources[key] = ds
	f.upserts++
	return nil
}

func (f *fakeGrafanaClient) DeleteDatasource(_ context.Context, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	for name, ds := range f.datasources {
		if ds.UID == uid || name == uid {
			delete(f.datasources, name)
			f.deletes++
			return nil
		}
	}
	return nil
}

func (f *fakeGrafanaClient) ListDashboards(context.Context) ([]GrafanaDashboard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]GrafanaDashboard, 0, len(f.dashboards))
	for _, d := range f.dashboards {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (f *fakeGrafanaClient) UpsertDashboard(_ context.Context, d GrafanaDashboard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.upsertErr != nil {
		return f.upsertErr
	}
	d.Managed = true
	if d.Hash == "" {
		d.Hash = DashboardHash(d)
	}
	f.dashboards[d.UID] = d
	f.upserts++
	return nil
}

func (f *fakeGrafanaClient) DeleteDashboard(_ context.Context, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.dashboards[uid]; ok {
		delete(f.dashboards, uid)
		f.deletes++
	}
	return nil
}

func (f *fakeGrafanaClient) EnsureFolder(_ context.Context, folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.folderErr != nil {
		return f.folderErr
	}
	f.folders[folder] = true
	return nil
}

type fakeCacheSync struct {
	synced bool
	calls  int
}

func (f *fakeCacheSync) WaitForCacheSync(context.Context) bool {
	f.calls++
	return f.synced
}

type fakeScopeClient struct {
	tenants map[string]TenantScopeInfo
	err     error
	calls   int
}

func (f *fakeScopeClient) TenantScope(_ context.Context, tenantId string) (*TenantScopeInfo, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if info, ok := f.tenants[tenantId]; ok {
		return &info, nil
	}
	return nil, fmt.Errorf("%w: tenant %q", ErrTenantNotFound, tenantId)
}

type fakeStatusProvider struct {
	resp *MonitoringStatusResponse
	err  error
}

func (f *fakeStatusProvider) MonitoringStatus(context.Context) (*MonitoringStatusResponse, error) {
	return f.resp, f.err
}

type fakeStatusAuthorizer struct {
	user string
	err  error
}

func (f *fakeStatusAuthorizer) Authorize(context.Context, *http.Request) (string, error) {
	return f.user, f.err
}

// fakeClock is a deterministic clock; it embeds RealClock semantics for Now.
type fixedClock struct{ now time.Time }

func (f fixedClock) Now() time.Time { return f.now }

// newTestReconciler builds a reconciler with in-memory Secrets and fake client.
func newTestReconciler(cl client.Client, rec *record.FakeRecorder, settings OperatorSettings) *MonitoringStackReconciler {
	if rec == nil {
		rec = testRecorder()
	}
	metrics := testMetrics()
	r := &MonitoringStackReconciler{
		Client:          cl,
		DirectClient:    cl,
		Recorder:        rec,
		Clock:           fixedClock{now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		Metrics:         metrics,
		SecretReader:    ClientSecretReader{Reader: cl},
		DiscoveryReader: cl,
		Settings:        settings,
		AttachValidator: &AttachValidator{
			Secrets: ClientSecretReader{Reader: cl},
			Metrics: metrics,
		},
		Alerting: &AlertingManager{
			Client:   cl,
			Metrics:  metrics,
			Recorder: rec,
			Clock:    fixedClock{now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	return r
}

func markStackReadyChildren(t *testing.T, cl client.Client, namespace string) {
	t.Helper()
	ctx := context.Background()
	stsList := &appsv1.StatefulSetList{}
	if err := cl.List(ctx, stsList, client.InNamespace(namespace)); err != nil {
		t.Fatalf("list statefulsets: %v", err)
	}
	for i := range stsList.Items {
		sts := &stsList.Items[i]
		desired := int32(1)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		sts.Status.ReadyReplicas = desired
		if err := cl.Status().Update(ctx, sts); err != nil {
			t.Fatalf("update statefulset %s status: %v", sts.Name, err)
		}
	}
	depList := &appsv1.DeploymentList{}
	if err := cl.List(ctx, depList, client.InNamespace(namespace)); err != nil {
		t.Fatalf("list deployments: %v", err)
	}
	for i := range depList.Items {
		dep := &depList.Items[i]
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		dep.Status.ReadyReplicas = desired
		if err := cl.Status().Update(ctx, dep); err != nil {
			t.Fatalf("update deployment %s status: %v", dep.Name, err)
		}
	}
}

func testLogger() logr.Logger { return logr.Discard() }
