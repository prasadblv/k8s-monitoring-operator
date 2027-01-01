package otel

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, appsv1.AddToScheme, networkingv1.AddToScheme,
		policyv1.AddToScheme, storagev1.AddToScheme, v1alpha1.AddToScheme,
	} {
		if err := fn(s); err != nil {
			t.Fatalf("scheme: %v", err)
		}
	}
	return s
}

func newFakeClient(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.OTelCollector{}, &v1alpha1.Instrumentation{},
			&v1alpha1.BatchJob{}, &appsv1.DaemonSet{}, &appsv1.StatefulSet{}).
		Build()
}

func testRecorder() *record.FakeRecorder { return record.NewFakeRecorder(100) }

func drainEvents(rec *record.FakeRecorder) []string {
	if rec == nil {
		return nil
	}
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

func hasEvent(events []string, reason string) bool {
	for _, e := range events {
		if strings.Contains(e, reason) {
			return true
		}
	}
	return false
}

func validCollector(name, ns string) *v1alpha1.OTelCollector {
	return &v1alpha1.OTelCollector{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: 1, UID: types.UID("uid-" + name)},
		Spec: v1alpha1.OTelCollectorSpec{
			Mode:      v1alpha1.OTelCollectorModeDaemonSet,
			Receivers: []string{"otlp/grpc", "otlp/http"},
			Exporters: []string{"otlp"},
		},
	}
}

func boolPtr(v bool) *bool          { return &v }
func int32Ptr(v int32) *int32       { return &v }
func int64Ptr(v int64) *int64       { return &v }
func float64Ptr(v float64) *float64 { return &v }
func uint64Ptr(v uint64) *uint64    { return &v }

func fixedAllowlist() *Allowlist {
	return &Allowlist{Images: map[string][]string{
		"java":   {"registry.local/otel/instrumentation-java@sha256:aaaa"},
		"python": {"registry.local/otel/instrumentation-python@sha256:bbbb"},
		"go":     {"registry.local/otel/instrumentation-go@sha256:cccc"},
		"rust":   {"registry.local/otel/instrumentation-rust@sha256:dddd"},
	}}
}

type fakeScopeClient struct {
	ownership map[string]NamespaceOwnership
	tenants   map[string]TenantScope
	err       error
}

func (f *fakeScopeClient) NamespaceOwnership(_ context.Context, ns string) (NamespaceOwnership, error) {
	if f.err != nil {
		return NamespaceOwnership{}, f.err
	}
	if o, ok := f.ownership[ns]; ok {
		return o, nil
	}
	return NamespaceOwnership{Namespace: ns, Mapped: false}, nil
}

func (f *fakeScopeClient) TenantScope(_ context.Context, id string) (TenantScope, error) {
	if f.err != nil {
		return TenantScope{}, f.err
	}
	if s, ok := f.tenants[id]; ok {
		return s, nil
	}
	return TenantScope{TenantID: id, Active: false}, nil
}

type fakeStreamAdapter struct {
	name    string
	typ     string
	fail    bool
	healthy bool
	sent    []StreamMessage
}

func (f *fakeStreamAdapter) Name() string { return f.name }
func (f *fakeStreamAdapter) Type() string { return f.typ }
func (f *fakeStreamAdapter) Send(_ context.Context, msgs []StreamMessage) error {
	if f.fail {
		return ErrAdapterUnavailable
	}
	f.sent = append(f.sent, msgs...)
	f.healthy = true
	return nil
}
func (f *fakeStreamAdapter) Healthy() bool { return f.healthy }
func (f *fakeStreamAdapter) Close() error  { return nil }

type fakeBatchBackend struct {
	name        string
	queryErr    error
	writeErr    error
	queryResult BatchResult
	queries     int
	writes      int
	outRef      string
}

func (f *fakeBatchBackend) Name() string { return f.name }
func (f *fakeBatchBackend) Query(_ context.Context, _ string) (BatchResult, error) {
	f.queries++
	if f.queryErr != nil {
		return BatchResult{}, f.queryErr
	}
	return f.queryResult, nil
}
func (f *fakeBatchBackend) Write(_ context.Context, ref string, _ BatchResult) (OutputWrite, error) {
	f.writes++
	if f.writeErr != nil {
		return OutputWrite{}, f.writeErr
	}
	if ref == "" {
		ref = f.outRef
	}
	return OutputWrite{Ref: ref, Bytes: 16, Format: "json"}, nil
}
func (f *fakeBatchBackend) Healthy(context.Context) error { return nil }
func (f *fakeBatchBackend) RetentionParams() map[string]string {
	return map[string]string{"profile": f.name}
}

type fakeClocker struct{ t time.Time }

func (c *fakeClocker) Now() time.Time { return c.t }

var _ ports.Clock = (*fakeClocker)(nil)
