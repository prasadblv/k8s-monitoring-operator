package otel

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestR06ResourceQuantityErrorsNoPanic(t *testing.T) {
	if _, err := containerResources("bad", "256Mi", "1", "1Gi"); err == nil {
		t.Fatal("invalid cpu request must return error")
	}
	if _, err := containerResources("200m", "bad", "1", "1Gi"); err == nil {
		t.Fatal("invalid memory request must return error")
	}
	if _, err := containerResources("200m", "256Mi", "bad", "1Gi"); err == nil {
		t.Fatal("invalid cpu limit must return error")
	}
	if _, err := containerResources("200m", "256Mi", "1", "bad"); err == nil {
		t.Fatal("invalid memory limit must return error")
	}
	base, err := containerResources("200m", "256Mi", "1", "1Gi")
	if err != nil {
		t.Fatalf("valid resources: %v", err)
	}
	if _, err := applyResourceLimitOverrides(base, &v1alpha1.ResourceLimits{CPU: "not-a-quantity"}); err == nil {
		t.Fatal("invalid resourceLimits.cpu must return error")
	}
	if _, err := applyResourceLimitOverrides(base, &v1alpha1.ResourceLimits{Memory: "1Zi"}); err == nil {
		t.Fatal("invalid resourceLimits.memory must return error")
	}
	if _, err := parseResourceQuantity("cpu", "bad"); err == nil {
		t.Fatal("parseResourceQuantity invalid must return error")
	}
	// Static package quantities parse successfully.
	for _, q := range []resource.Quantity{agentQueueQuantity, gatewayQueueQuantity, brokerStorageQuantity, sidecarQueueQuantity} {
		if q.IsZero() {
			t.Fatal("static quantity must not be zero")
		}
	}
	// Direct render helpers called with unvalidated invalid limits return an
	// error instead of panicking.
	c := validCollector("badq", "monitoring")
	c.Spec.ResourceLimits = &v1alpha1.ResourceLimits{CPU: "invalid"}
	if _, err := renderAgentDaemonSet(c, "ds", RenderOptions{}); err == nil {
		t.Fatal("renderAgentDaemonSet invalid quantity must return error")
	}
	if _, err := renderGatewayStatefulSet(c, "sts", RenderOptions{}); err == nil {
		t.Fatal("renderGatewayStatefulSet invalid quantity must return error")
	}
	if _, err := RenderCollector(c, RenderOptions{}); err == nil {
		t.Fatal("RenderCollector invalid quantity must return error")
	}
}

func TestR03ReconcilerForbiddenTerminal(t *testing.T) {
	ctx := context.Background()
	gr := schema.GroupResource{Group: "monitoring.platform.io", Resource: "otelcollectors"}
	forbidden := apierrors.NewForbidden(gr, "denied", errors.New("rbac denied"))

	t.Run("collector forbidden create marks Failed condition and stops retrying", func(t *testing.T) {
		c := validCollector("forb", "monitoring")
		c.Finalizers = []string{CollectorFinalizer}
		cl := newFakeClient(t, c)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return forbidden
			},
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				// allow collector get/status get but forbid child get (already NotFound)
				return c.Get(ctx, key, obj, opts...)
			},
		})
		rec := testRecorder()
		r := &OTelCollectorReconciler{Client: ic, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
		res, err := r.Reconcile(ctx, ctrlReq(c))
		if err != nil || res.RequeueAfter != 0 || res.Requeue {
			t.Fatalf("forbidden must be terminal nil error/no requeue: res=%+v err=%v", res, err)
		}
		got := &v1alpha1.OTelCollector{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(c), got)
		if got.Status.Phase != "Failed" {
			t.Fatalf("phase = %q, want Failed", got.Status.Phase)
		}
		if len(got.Status.Conditions) == 0 || got.Status.Conditions[0].Reason != "AuthorizationFailed" {
			t.Fatalf("expected AuthorizationFailed condition: %+v", got.Status.Conditions)
		}
		if !hasEvent(drainEvents(rec), EventCollectorInvalid) {
			t.Fatal("CollectorInvalid event missing for forbidden failure")
		}
	})
	t.Run("collector forbidden get emits event and returns nil", func(t *testing.T) {
		c := validCollector("forbget", "monitoring")
		cl := newFakeClient(t, c)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &OTelCollectorReconciler{Client: ic, Recorder: rec, Metrics: NewMetrics(nil)}
		res, err := r.Reconcile(ctx, ctrlReq(c))
		if err != nil || res.Requeue || res.RequeueAfter != 0 {
			t.Fatalf("forbidden get must be terminal: res=%+v err=%v", res, err)
		}
		if !hasEvent(drainEvents(rec), EventCollectorInvalid) {
			t.Fatal("expected authorization event on forbidden get")
		}
	})
	t.Run("instrumentation forbidden list marks Failed and does not requeue", func(t *testing.T) {
		ins := &v1alpha1.Instrumentation{
			ObjectMeta: metav1.ObjectMeta{Name: "ins", Namespace: "app", Generation: 1, UID: "uid-ins"},
			Spec: v1alpha1.InstrumentationSpec{
				Selector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "x"}},
				Language: v1alpha1.InstrumentationLanguageJava,
			},
		}
		cl := newFakeClient(t, ins)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &InstrumentationReconciler{Client: ic, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil),
			Workloads: KubeWorkloadLister{Reader: cl}, AllowlistProvider: func(context.Context) (*Allowlist, error) { return fixedAllowlist(), nil }}
		res, err := r.Reconcile(ctx, reqFor(ins))
		if err != nil || res.RequeueAfter != 0 || res.Requeue {
			t.Fatalf("forbidden list must be terminal: res=%+v err=%v", res, err)
		}
		got := &v1alpha1.Instrumentation{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(ins), got)
		if got.Status.Phase != "Failed" || got.Status.Conditions[0].Reason != "AuthorizationFailed" {
			t.Fatalf("instrumentation status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventInstrumentationUnsupported) {
			t.Fatal("instrumentation authorization event missing")
		}
	})
	t.Run("instrumentation forbidden get is terminal", func(t *testing.T) {
		ins := &v1alpha1.Instrumentation{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "app"}}
		cl := newFakeClient(t, ins)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &InstrumentationReconciler{Client: ic, Recorder: rec, Metrics: NewMetrics(nil)}
		res, err := r.Reconcile(ctx, reqFor(ins))
		if err != nil || res.Requeue || res.RequeueAfter != 0 {
			t.Fatalf("forbidden get must be terminal: res=%+v err=%v", res, err)
		}
		if !hasEvent(drainEvents(rec), EventInstrumentationUnsupported) {
			t.Fatal("expected event on forbidden get")
		}
	})
	t.Run("batchjob forbidden finalizer update marks Failed and stops retrying", func(t *testing.T) {
		job := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "monitoring", Generation: 1, UID: "uid-job"},
			Spec:       v1alpha1.BatchJobSpec{Backend: v1alpha1.BatchBackendRef{Backend: "oss-default"}, Query: "promql: up"},
		}
		cl := newFakeClient(t, job)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &BatchJobReconciler{Client: ic, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: NewMetrics(nil)}
		res, err := r.Reconcile(ctx, reqFor(job))
		if err != nil || res.Requeue || res.RequeueAfter != 0 {
			t.Fatalf("forbidden update must be terminal: res=%+v err=%v", res, err)
		}
		got := &v1alpha1.BatchJob{}
		_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
		if got.Status.State != BatchStateFailed || got.Status.Conditions[0].Reason != "AuthorizationFailed" {
			t.Fatalf("batchjob forbidden status wrong: %+v", got.Status)
		}
		if !hasEvent(drainEvents(rec), EventBatchJobFailed) {
			t.Fatal("BatchJobFailed event missing")
		}
	})
	t.Run("batchjob forbidden status update is terminal", func(t *testing.T) {
		job := &v1alpha1.BatchJob{
			ObjectMeta: metav1.ObjectMeta{Name: "job2", Namespace: "monitoring", Generation: 1, UID: "uid-job2", Finalizers: []string{BatchJobFinalizer}},
			Spec:       v1alpha1.BatchJobSpec{Backend: v1alpha1.BatchBackendRef{Backend: "oss-default"}, Query: "promql: up"},
		}
		fb := &fakeBatchBackend{name: BatchBackendOSSDefault}
		reg := NewBatchBackendRegistry()
		reg.Register(BatchBackendOSSDefault, fb)
		metrics := NewMetrics(nil)
		runner := NewBatchJobRunner(reg, &fakeClocker{t: time.Unix(1000, 0)}, metrics, NewDLQ(8, metrics))
		cl := newFakeClient(t, job)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*v1alpha1.BatchJob); ok {
					// forbid status subresource update via SubResourceUpdate?
					return forbidden
				}
				return c.Update(ctx, obj, opts...)
			},
			SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &BatchJobReconciler{Client: ic, Recorder: rec, Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: metrics, Runner: runner}
		res, err := r.Reconcile(ctx, reqFor(job))
		if err != nil || res.Requeue || res.RequeueAfter != 0 {
			t.Fatalf("forbidden status update must be terminal: res=%+v err=%v", res, err)
		}
		if !hasEvent(drainEvents(rec), EventBatchJobFailed) {
			t.Fatal("expected BatchJobFailed event on forbidden status update")
		}
	})
	t.Run("batchjob forbidden get is terminal", func(t *testing.T) {
		job := &v1alpha1.BatchJob{ObjectMeta: metav1.ObjectMeta{Name: "job3", Namespace: "monitoring"}}
		cl := newFakeClient(t, job)
		ic := interceptor.NewClient(cl, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return forbidden
			},
		})
		rec := testRecorder()
		r := &BatchJobReconciler{Client: ic, Recorder: rec, Metrics: NewMetrics(nil)}
		res, err := r.Reconcile(ctx, reqFor(job))
		if err != nil || res.Requeue || res.RequeueAfter != 0 {
			t.Fatalf("forbidden get must be terminal: res=%+v err=%v", res, err)
		}
		if !hasEvent(drainEvents(rec), EventBatchJobFailed) {
			t.Fatal("expected event on forbidden get")
		}
	})
}

func ctrlReq(obj client.Object) ctrl.Request {
	return ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)}
}

func reqFor(obj client.Object) ctrl.Request { return ctrlReq(obj) }

func TestR04OfflineBrokerProtocolAndSigV4(t *testing.T) {
	ctx := context.Background()
	bundle, err := newTestPKI(t)
	if err != nil {
		t.Fatalf("generate test PKI: %v", err)
	}
	broker := NewOfflineBroker(OfflineBrokerConfig{
		Addr: "127.0.0.1:0",
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{bundle.serverCert},
			ClientCAs:    bundle.caPool,
			ClientAuth:   tls.RequireAndVerifyClientCert,
		},
	})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- broker.Start(runCtx) }()
	select {
	case <-broker.Ready():
	case <-time.After(2 * time.Second):
		t.Fatal("offline broker did not become ready")
	}
	defer func() {
		cancel()
		<-done
	}()
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{bundle.clientCert}, RootCAs: bundle.caPool, ServerName: "broker.test"}
	transport := &TLSTransport{TLSConfig: clientTLS, Timeout: 2 * time.Second}
	if err := transport.Publish(ctx, broker.Addr(), TopicCNICSIMetrics, "key-1", []byte(`{"hello":"broker"}`)); err != nil {
		t.Fatalf("produce to offline broker failed: %v", err)
	}
	consumer := &FramedBrokerConsumer{Broker: broker.Addr(), TLSConfig: func(context.Context) (*tls.Config, error) { return clientTLS, nil }, Timeout: 2 * time.Second}
	msgs, next, err := consumer.Fetch(ctx, TopicCNICSIMetrics, 0, 10)
	if err != nil || len(msgs) != 1 || msgs[0].Key != "key-1" || string(msgs[0].Payload) != `{"hello":"broker"}` || next != 1 {
		t.Fatalf("fetch from offline broker wrong: msgs=%+v next=%d err=%v", msgs, next, err)
	}
	// mTLS is enforced: a client without a certificate is rejected.
	noCert := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: bundle.caPool, ServerName: "broker.test"}
	if err := (&TLSTransport{TLSConfig: noCert, Timeout: time.Second}).Publish(ctx, broker.Addr(), TopicCNICSIMetrics, "k", []byte("x")); err == nil {
		t.Fatal("offline broker must reject clients without mTLS certificate")
	}
	// Invalid topic is rejected with an explicit protocol error.
	badConsumer := &FramedBrokerConsumer{Broker: broker.Addr(), TLSConfig: func(context.Context) (*tls.Config, error) { return clientTLS, nil }, Timeout: time.Second}
	if _, _, err := badConsumer.Fetch(ctx, "", 0, 10); err == nil {
		t.Fatal("empty topic must be rejected")
	}
	// Health op over raw framed connection.
	conn, err := (&tls.Dialer{Config: clientTLS, NetDialer: &net.Dialer{}}).DialContext(ctx, "tcp", broker.Addr())
	if err != nil {
		t.Fatalf("dial broker health: %v", err)
	}
	if err := writeFramedFrame(conn, brokerRequest{Op: "health"}); err != nil {
		t.Fatalf("write health: %v", err)
	}
	var healthResp brokerResponse
	if err := readFramedFrame(conn, &healthResp); err != nil || !healthResp.OK {
		t.Fatalf("health response wrong: %+v err=%v", healthResp, err)
	}
	_ = conn.Close()
	// Malformed frame returns an error response instead of crashing.
	rawConn, err := (&tls.Dialer{Config: clientTLS, NetDialer: &net.Dialer{}}).DialContext(ctx, "tcp", broker.Addr())
	if err != nil {
		t.Fatalf("dial malformed: %v", err)
	}
	_, _ = rawConn.Write([]byte("badframe"))
	var errResp brokerResponse
	if err := readFramedFrame(rawConn, &errResp); err != nil || errResp.OK {
		t.Fatalf("malformed frame should return error response: %+v err=%v", errResp, err)
	}
	_ = rawConn.Close()

	// SigV4 verifier for Kinesis-compatible adapter.
	const accessKey, secretKey, region = "AKIDTEST", "secret-test-key", "us-test-1"
	verifier := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := verifySigV4(r, body, accessKey, secretKey, region, "kinesis"); err != nil {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(err.Error()))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer verifier.Close()
	secrets := fakeSecretResolver{data: map[string]map[string][]byte{
		"kinesis-creds": {"accessKeyId": []byte(accessKey), "secretAccessKey": []byte(secretKey)},
	}}
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	ka, err := NewKinesisAdapter(KinesisAdapterConfig{
		Endpoint: verifier.URL, Stream: "telemetry.summaries", Region: region,
		Namespace: "ns", CredentialRef: &v1alpha1.CredentialSecretRef{Name: "kinesis-creds"},
		Resolver: secrets, HTTPClient: verifier.Client(), Clock: &fakeClocker{t: now}, Metrics: NewMetrics(nil),
	})
	if err != nil {
		t.Fatalf("kinesis adapter: %v", err)
	}
	if err := ka.Send(ctx, []StreamMessage{{ID: "m1", Payload: []byte(`{"a":1}`)}}); err != nil {
		t.Fatalf("kinesis SigV4 request rejected: %v", err)
	}
	// Wrong secret is rejected by the verifier and marks adapter unhealthy.
	badSecrets := fakeSecretResolver{data: map[string]map[string][]byte{
		"kinesis-creds": {"accessKeyId": []byte(accessKey), "secretAccessKey": []byte("wrong-secret")},
	}}
	kaBad, _ := NewKinesisAdapter(KinesisAdapterConfig{
		Endpoint: verifier.URL, Stream: "telemetry.summaries", Region: region,
		Namespace: "ns", CredentialRef: &v1alpha1.CredentialSecretRef{Name: "kinesis-creds"},
		Resolver: badSecrets, HTTPClient: verifier.Client(), Clock: &fakeClocker{t: now}, Metrics: NewMetrics(nil),
	})
	if err := kaBad.Send(ctx, []StreamMessage{{ID: "m2", Payload: []byte(`{"a":2}`)}}); err == nil || kaBad.Healthy() {
		t.Fatalf("invalid SigV4 signature must be rejected: err=%v healthy=%v", err, kaBad.Healthy())
	}
}

// verifySigV4 is an independent test-server verifier for the AWS SigV4
// Authorization header, canonical request and signing key chain.
func verifySigV4(r *http.Request, body []byte, accessKey, secretKey, region, service string) error {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		return fmt.Errorf("missing AWS4-HMAC-SHA256 Authorization header: %q", auth)
	}
	parts := strings.Split(strings.TrimPrefix(auth, "AWS4-HMAC-SHA256 "), ", ")
	fields := map[string]string{}
	for _, p := range parts {
		k, v, ok := strings.Cut(p, "=")
		if ok {
			fields[k] = v
		}
	}
	credParts := strings.Split(fields["Credential"], "/")
	if len(credParts) != 5 || credParts[0] != accessKey || credParts[1] != r.Header.Get("X-Amz-Date")[:8] || credParts[2] != region || credParts[3] != service || credParts[4] != "aws4_request" {
		return fmt.Errorf("credential scope invalid: %v", credParts)
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if len(amzDate) != 16 || amzDate[8] != 'T' || amzDate[15] != 'Z' {
		return fmt.Errorf("X-Amz-Date invalid: %q", amzDate)
	}
	payloadHash := sha256Hex(body)
	if r.Header.Get("X-Amz-Content-Sha256") != payloadHash {
		return fmt.Errorf("payload hash mismatch")
	}
	signedHeaders := fields["SignedHeaders"]
	var canonicalHeaders strings.Builder
	for _, h := range strings.Split(signedHeaders, ";") {
		var val string
		switch h {
		case "host":
			val = r.Host
		default:
			val = r.Header.Get(h)
		}
		canonicalHeaders.WriteString(h + ":" + strings.TrimSpace(val) + "\n")
	}
	uri := r.URL.EscapedPath()
	if uri == "" {
		uri = "/"
	}
	canonicalRequest := strings.Join([]string{
		r.Method, uri, r.URL.Query().Encode(), canonicalHeaders.String(), signedHeaders, payloadHash,
	}, "\n")
	scope := strings.Join(credParts[1:], "/")
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonicalRequest))}, "\n")
	signingKey := hmacSHA256([]byte("AWS4"+secretKey), []byte(credParts[1]))
	signingKey = hmacSHA256(signingKey, []byte(region))
	signingKey = hmacSHA256(signingKey, []byte(service))
	signingKey = hmacSHA256(signingKey, []byte("aws4_request"))
	want := fmt.Sprintf("%x", hmacSHA256(signingKey, []byte(stringToSign)))
	if fields["Signature"] != want {
		return fmt.Errorf("signature mismatch: got %s want %s", fields["Signature"], want)
	}
	return nil
}

type fakeSecretResolver struct {
	data map[string]map[string][]byte
	err  error
}

func (f fakeSecretResolver) Resolve(_ context.Context, namespace string, ref *v1alpha1.CredentialSecretRef) (map[string][]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	if ref == nil {
		return nil, nil
	}
	d, ok := f.data[ref.Name]
	if !ok {
		return nil, fmt.Errorf("secret %q not found", ref.Name)
	}
	if ref.Key != "" {
		if v, ok := d[ref.Key]; ok {
			return map[string][]byte{ref.Key: append([]byte(nil), v...)}, nil
		}
		return nil, fmt.Errorf("secret %q has no key %q", ref.Name, ref.Key)
	}
	out := map[string][]byte{}
	for k, v := range d {
		out[k] = append([]byte(nil), v...)
	}
	return out, nil
}

type testPKI struct {
	caCert     *x509.Certificate
	caPool     *x509.CertPool
	serverCert tls.Certificate
	clientCert tls.Certificate
}

func newTestPKI(t *testing.T) (*testPKI, error) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	makeLeaf := func(commonName string, ext []x509.ExtKeyUsage, dnsNames []string) (tls.Certificate, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, err
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()),
			Subject:      pkix.Name{CommonName: commonName},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  ext,
			DNSNames:     dnsNames,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			return tls.Certificate{}, err
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return tls.Certificate{}, err
		}
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		return tls.X509KeyPair(certPEM, keyPEM)
	}
	server, err := makeLeaf("broker.test", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []string{
		"broker.test",
		"clickhouse.monitoring-system.svc.cluster.local",
		"mimir.monitoring-system.svc.cluster.local",
		"prometheus.monitoring-system.svc.cluster.local",
		"minio.monitoring-system.svc.cluster.local",
	})
	if err != nil {
		return nil, err
	}
	client, err := makeLeaf("client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)
	if err != nil {
		return nil, err
	}
	return &testPKI{caCert: caCert, caPool: pool, serverCert: server, clientCert: client}, nil
}

func TestR05BatchBackendProfilesAndCA(t *testing.T) {
	ctx := context.Background()
	// Every allowed backend profile resolves (config-only swap).
	for _, name := range []string{"oss-default", "mimir", "prometheus", "clickhouse", "s3", "minio"} {
		resolver := &BatchBackendResolver{OperatorNamespace: "monitoring-system"}
		b, err := resolver.Resolve(ctx, "monitoring", &v1alpha1.BatchBackendRef{Backend: name})
		if err != nil || b == nil || b.Name() != name {
			t.Fatalf("backend %q resolve failed: %v %v", name, b, err)
		}
	}
	// Unknown backend is a clear terminal error.
	if _, err := (&BatchBackendResolver{}).Resolve(ctx, "monitoring", &v1alpha1.BatchBackendRef{Backend: "snowflake"}); err == nil {
		t.Fatal("unknown backend must return a clear error")
	}
	// TLS CA honoring: generate a cert valid for clickhouse service DNS, route
	// dials to a test TLS server, and prove CA from credential Secret works and
	// a missing CA fails TLS verification.
	pki, err := newTestPKI(t)
	if err != nil {
		t.Fatalf("pki: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(`{"rows":[{"v":1}],"rowCount":1}`))
		case "/api/v1/output":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pki.serverCert}}
	srv.StartTLS()
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pki.caCert.Raw})
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	secrets := fakeSecretResolver{data: map[string]map[string][]byte{
		"batch-creds": {"token": []byte("tok"), "ca.crt": caPEM},
		"no-ca-creds": {"token": []byte("tok")},
	}}
	clock := &fakeClocker{t: time.Unix(1000, 0)}
	metrics := NewMetrics(nil)
	resolver := &BatchBackendResolver{
		OperatorNamespace: "monitoring-system", Secrets: secrets,
		DialContext: dial,
	}
	runner := NewBatchJobRunner(NewBatchBackendRegistry(), clock, metrics, NewDLQ(8, metrics))
	runner.Resolver = resolver
	runner.Backoff = time.Millisecond
	res, err := runner.ExecuteJobWithRef(ctx, "job-ca", "run-1", "monitoring",
		&v1alpha1.BatchBackendRef{Backend: "clickhouse", CredentialSecretRef: &v1alpha1.CredentialSecretRef{Name: "batch-creds"}},
		"promql: up", 2, 0, "s3://batch-output/x")
	if err != nil || res.State != BatchStateSucceeded {
		t.Fatalf("TLS CA batch job failed: %+v err=%v", res, err)
	}
	// Missing CA must fail TLS verification (no insecure skip).
	resBad, err := runner.ExecuteJobWithRef(ctx, "job-noca", "run-1", "monitoring",
		&v1alpha1.BatchBackendRef{Backend: "clickhouse", CredentialSecretRef: &v1alpha1.CredentialSecretRef{Name: "no-ca-creds"}},
		"promql: up", 2, 0, "s3://batch-output/x")
	if err != nil || resBad.State != BatchStateFailed {
		t.Fatalf("missing CA must fail TLS verification: %+v err=%v", resBad, err)
	}
	// Config-only backend swap works with same API.
	resSwap, err := runner.ExecuteJobWithRef(ctx, "job-swap", "run-1", "monitoring",
		&v1alpha1.BatchBackendRef{Backend: "s3", CredentialSecretRef: &v1alpha1.CredentialSecretRef{Name: "batch-creds"}},
		"sql: select count(*) from t", 2, 0, "s3://batch-output/x")
	if err != nil || resSwap.State != BatchStateSucceeded {
		t.Fatalf("backend swap failed: %+v err=%v", resSwap, err)
	}
	// Unknown backend through runner is terminal Failed with clear message.
	resUnknown, err := runner.ExecuteJobWithRef(ctx, "job-unknown", "run-1", "monitoring",
		&v1alpha1.BatchBackendRef{Backend: "snowflake"}, "promql: up", 2, 0, "s3://batch-output/x")
	if err != nil || resUnknown.State != BatchStateFailed || !strings.Contains(resUnknown.Error, "snowflake") {
		t.Fatalf("unknown backend should fail terminally: %+v err=%v", resUnknown, err)
	}
	// Settings provide endpoint/credentialSecret/caConfigMap (config-only).
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: OperatorOTelConfigMapName, Namespace: "monitoring-system"},
		Data: map[string]string{
			"batch.backend.clickhouse.endpoint":         "https://clickhouse.monitoring-system.svc.cluster.local:8443",
			"batch.backend.clickhouse.credentialSecret": "batch-creds",
			"batch.backend.clickhouse.caConfigMap":      "batch-ca",
		},
	}
	caCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "batch-ca", Namespace: "monitoring-system"},
		Data:       map[string]string{"ca.crt": string(caPEM)},
	}
	cl := newFakeClient(t, cm, caCM)
	settings, err := LoadBatchBackendSettings(ctx, cl, "monitoring-system")
	if err != nil || settings.Endpoints["clickhouse"] == "" || settings.CredentialRef["clickhouse"].Name != "batch-creds" {
		t.Fatalf("settings load wrong: %+v err=%v", settings, err)
	}
	resolver2 := &BatchBackendResolver{Settings: settings, Secrets: fakeSecretResolver{data: map[string]map[string][]byte{
		"batch-creds": {"token": []byte("tok")}, // CA comes from caConfigMap
	}}, Reader: cl, OperatorNamespace: "monitoring-system", DialContext: dial}
	runner2 := NewBatchJobRunner(nil, clock, metrics, NewDLQ(8, metrics))
	runner2.Resolver = resolver2
	resSettings, err := runner2.ExecuteJobWithRef(ctx, "job-settings", "run-1", "monitoring",
		&v1alpha1.BatchBackendRef{Backend: "clickhouse"}, "promql: up", 2, 0, "s3://batch-output/x")
	if err != nil || resSettings.State != BatchStateSucceeded {
		t.Fatalf("settings CA ConfigMap batch job failed: %+v err=%v", resSettings, err)
	}
	// Per-job endpoint override wins (bad public endpoint rejected).
	resolverOverride := &BatchBackendResolver{OperatorNamespace: "monitoring-system"}
	if _, err := resolverOverride.Resolve(ctx, "monitoring", &v1alpha1.BatchBackendRef{Backend: "clickhouse", Endpoint: "https://public.example.com"}); err == nil {
		t.Fatal("public endpoint override must be rejected")
	}
}

func TestR05BatchJobReconcilerUsesCollectorBackendProfile(t *testing.T) {
	ctx := context.Background()
	job := &v1alpha1.BatchJob{
		ObjectMeta: metav1.ObjectMeta{Name: "profile-job", Namespace: "monitoring", Generation: 1, UID: "uid-profile", Finalizers: []string{BatchJobFinalizer}},
		Spec: v1alpha1.BatchJobSpec{
			Backend: v1alpha1.BatchBackendRef{Backend: "clickhouse"},
			Query:   "promql: up",
		},
	}
	c := validCollector("cols", "monitoring")
	c.Spec.Batch = &v1alpha1.Batch{BackendProfile: &v1alpha1.BatchBackendRef{
		Backend: "clickhouse", Endpoint: "https://clickhouse.monitoring-system.svc.cluster.local:8443",
		CredentialSecretRef: &v1alpha1.CredentialSecretRef{Name: "batch-creds"},
	}}
	fb := &fakeBatchBackend{name: "clickhouse"}
	reg := NewBatchBackendRegistry()
	reg.Register("clickhouse", fb)
	metrics := NewMetrics(nil)
	runner := NewBatchJobRunner(reg, &fakeClocker{t: time.Unix(1000, 0)}, metrics, NewDLQ(8, metrics))
	cl := newFakeClient(t, job, c)
	r := &BatchJobReconciler{Client: cl, Recorder: testRecorder(), Clock: &fakeClocker{t: time.Unix(1000, 0)}, Metrics: metrics, Runner: runner}
	gotRef := r.effectiveBackendRef(ctx, job)
	if gotRef.Endpoint != c.Spec.Batch.BackendProfile.Endpoint || gotRef.CredentialSecretRef == nil || gotRef.CredentialSecretRef.Name != "batch-creds" {
		t.Fatalf("collector batch.backendProfile not merged: %+v", gotRef)
	}
	if _, err := r.Reconcile(ctx, ctrlReq(job)); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &v1alpha1.BatchJob{}
	_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
	if got.Status.State != BatchStateSucceeded || fb.queries == 0 {
		t.Fatalf("batch job with collector profile failed: %+v", got.Status)
	}
}

func TestR07BatchJobScheduleErrorTerminal(t *testing.T) {
	ctx := context.Background()
	// "0 5 * * *" passes ValidateSchedule (valid 5-field cron) but is not
	// supported by NextScheduledRun, which must fail terminally instead of
	// looping with a zero-time requeue.
	fb := &fakeBatchBackend{name: BatchBackendOSSDefault}
	reg := NewBatchBackendRegistry()
	reg.Register(BatchBackendOSSDefault, fb)
	metrics := NewMetrics(nil)
	clock := &fakeClocker{t: time.Unix(1000, 0)}
	runner := NewBatchJobRunner(reg, clock, metrics, NewDLQ(8, metrics))
	job := &v1alpha1.BatchJob{
		ObjectMeta: metav1.ObjectMeta{Name: "badsched", Namespace: "monitoring", Generation: 1, UID: "uid-badsched", Finalizers: []string{BatchJobFinalizer}},
		Spec: v1alpha1.BatchJobSpec{
			Backend:  v1alpha1.BatchBackendRef{Backend: "oss-default"},
			Query:    "promql: up",
			Schedule: "0 5 * * *",
		},
	}
	cl := newFakeClient(t, job)
	rec := testRecorder()
	r := &BatchJobReconciler{Client: cl, Recorder: rec, Clock: clock, Metrics: metrics, Runner: runner}
	res, err := r.Reconcile(ctx, ctrlReq(job))
	if err != nil || res.RequeueAfter != 0 || res.Requeue {
		t.Fatalf("invalid schedule must terminate without requeue: res=%+v err=%v", res, err)
	}
	got := &v1alpha1.BatchJob{}
	_ = cl.Get(ctx, client.ObjectKeyFromObject(job), got)
	if got.Status.State != BatchStateFailed || got.Status.Conditions[0].Reason != "InvalidSchedule" {
		t.Fatalf("invalid schedule status wrong: %+v", got.Status)
	}
	if !hasEvent(drainEvents(rec), EventBatchJobFailed) {
		t.Fatal("BatchJobFailed event missing for invalid schedule")
	}
	// Subsequent reconcile is terminal no-op (no hot loop).
	res2, err := r.Reconcile(ctx, ctrlReq(job))
	if err != nil || res2.RequeueAfter != 0 || res2.Requeue {
		t.Fatalf("terminal invalid schedule must not loop: res=%+v err=%v", res2, err)
	}
	// Completed job with unsupported schedule in the scheduled branch also
	// terminates without requeue.
	done := metav1.NewTime(time.Unix(2000, 0))
	job2 := job.DeepCopy()
	job2.Name = "badsched2"
	job2.ResourceVersion = ""
	job2.UID = "uid-badsched2"
	job2.Status.State = BatchStateSucceeded
	job2.Status.CompletedAt = &done
	job2.Status.JobId = "bj-x"
	job2.Status.RunId = "run-1"
	cl2 := newFakeClient(t, job2)
	rec2 := testRecorder()
	r2 := &BatchJobReconciler{Client: cl2, Recorder: rec2, Clock: clock, Metrics: metrics, Runner: runner}
	res3, err := r2.Reconcile(ctx, ctrlReq(job2))
	if err != nil || res3.RequeueAfter != 0 || res3.Requeue {
		t.Fatalf("scheduled branch invalid schedule must terminate: res=%+v err=%v", res3, err)
	}
	got2 := &v1alpha1.BatchJob{}
	_ = cl2.Get(ctx, client.ObjectKeyFromObject(job2), got2)
	if got2.Status.State != BatchStateFailed || got2.Status.Conditions[0].Reason != "InvalidSchedule" {
		t.Fatalf("scheduled branch status wrong: %+v", got2.Status)
	}
}

// Helpers used by R-02 runtime tests below.

type fakeTopicConsumer struct {
	mu       sync.Mutex
	messages map[string][]ConsumerMessage
	err      error
	calls    int32
}

func (f *fakeTopicConsumer) Fetch(_ context.Context, topic string, offset int64, max int) ([]ConsumerMessage, int64, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.err != nil {
		return nil, offset, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ConsumerMessage
	next := offset
	for _, m := range f.messages[topic] {
		if m.Offset < offset {
			continue
		}
		if len(out) >= max {
			break
		}
		out = append(out, m)
		next = m.Offset + 1
	}
	return out, next, nil
}

type capturingAdapter struct {
	mu   sync.Mutex
	sent []StreamMessage
	fail bool
}

func (c *capturingAdapter) Name() string  { return "capturing" }
func (c *capturingAdapter) Type() string  { return "none" }
func (c *capturingAdapter) Healthy() bool { return !c.fail }
func (c *capturingAdapter) Close() error  { return nil }
func (c *capturingAdapter) Send(_ context.Context, msgs []StreamMessage) error {
	if c.fail {
		return ErrAdapterUnavailable
	}
	c.mu.Lock()
	c.sent = append(c.sent, msgs...)
	c.mu.Unlock()
	return nil
}

type fakeSummaryProvider struct{ summaries []*TelemetrySummary }

func (f fakeSummaryProvider) Summaries(context.Context, time.Time, time.Time) ([]*TelemetrySummary, error) {
	return f.summaries, nil
}

type fakeUsageProvider struct {
	samples   []UsageSample
	available bool
	err       error
}

func (f fakeUsageProvider) Usage(context.Context, string, string, string, time.Time, time.Time) ([]UsageSample, bool, error) {
	return f.samples, f.available, f.err
}

func TestR02RuntimeWiringIngestAggregateAndStatus(t *testing.T) {
	ctx := context.Background()
	metrics := NewMetrics(nil)
	status := &AdapterStatusCollector{Metrics: metrics}
	scope := &fakeScopeClient{ownership: map[string]NamespaceOwnership{
		"team-a": {Namespace: "team-a", TenantID: "tenant-a", Mapped: true},
	}}
	resolver := &AttributionResolver{Client: scope, ClusterID: "c1", EnrichTenantID: true, Metrics: metrics}
	c := validCollector("rt", "team-a")
	c.Spec.Streaming = &v1alpha1.Streaming{Backend: "none"}
	cl := newFakeClient(t, c)
	now := time.Date(2026, 1, 1, 12, 0, 30, 0, time.UTC)
	clock := &fakeClocker{t: now}
	cniMsg, _ := json.Marshal(CNICSIMetricRecord{
		Version: "v1", MessageID: "m1", Adapter: "cilium", Source: "cni", Namespace: "team-a",
		MetricName: "cni_rx_bytes", Value: 7, Timestamp: now,
	})
	consumer := &fakeTopicConsumer{messages: map[string][]ConsumerMessage{
		TopicCNICSIMetrics: {{Offset: 0, Key: "k", Payload: cniMsg}},
		TopicEbpfProfiles:  {{Offset: 0, Key: "e", Payload: []byte(`{"version":"v99","messageId":"bad","namespace":"team-a","profileData":"x"}`)}},
	}}
	publisher := &capturingAdapter{}
	rt, err := NewRuntime(RuntimeOptions{
		Namespace: "monitoring-system", ClusterID: "c1", Reader: cl, Metrics: metrics, Clock: clock,
		Status: status, Resolver: resolver, Consumer: consumer, Publisher: publisher,
		Summaries: fakeSummaryProvider{summaries: []*TelemetrySummary{{
			Version: "v1", SummaryID: "sum-1", TenantID: "tenant-a", ClusterID: "c1", Namespace: "team-a",
			WindowStart: now.Add(-time.Minute), WindowEnd: now, Counts: map[string]int64{"metrics": 5},
		}}},
		Usage: fakeUsageProvider{available: true, samples: []UsageSample{
			{TenantID: "tenant-a", Namespace: "team-a", Workload: "api", CPUCores: 2, MemoryBytes: 2 * 1024 * 1024 * 1024, Duration: time.Hour},
		}},
		VendorDiscovery:   fakeVendorDiscovery{detections: []VendorDetection{{Vendor: "portworx", Adapter: "other", Source: "csi"}}},
		PollInterval:      5 * time.Millisecond,
		AggregateInterval: time.Minute,
		BackoffMax:        50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	// Status source has live CNI and streaming sources registered.
	rt.DetectVendorsOnce(ctx)
	if err := rt.SyncAdapters(ctx); err != nil {
		t.Fatalf("SyncAdapters: %v", err)
	}
	statuses := rt.StatusSource().AdapterStatuses()
	if len(statuses) == 0 {
		t.Fatalf("status source has no live adapter statuses: %+v", statuses)
	}
	foundOffline, foundUnsupported := false, false
	for _, s := range statuses {
		if s.Name == "offline" {
			foundOffline = true
		}
		if s.Name == "other" && s.Status == "Unsupported" {
			foundUnsupported = true
		}
	}
	if !foundOffline || !foundUnsupported {
		t.Fatalf("expected offline streaming status and unsupported vendor status: %+v", statuses)
	}
	// PollOnce consumes Contract 23 and Contract 20 messages (malformed eBPF
	// goes to DLQ; CNI record ingested and attributed).
	if err := rt.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if len(rt.boundary.Ingested) != 1 || rt.boundary.Ingested[0].TenantID != "tenant-a" {
		t.Fatalf("CNI message not ingested/attributed: %+v", rt.boundary.Ingested)
	}
	if len(rt.dlq.Entries()) == 0 {
		t.Fatal("malformed eBPF profile must be DLQ'd")
	}
	// Second poll at advanced offsets returns no duplicate ingest.
	if err := rt.PollOnce(ctx); err != nil {
		t.Fatalf("second PollOnce: %v", err)
	}
	if len(rt.boundary.Ingested) != 1 {
		t.Fatalf("duplicate ingestion on second poll: %d", len(rt.boundary.Ingested))
	}
	// AggregateOnce publishes Contract 19 summary and Contract 21 cost metrics
	// (computed cpuHours/memGbHours) to their topics; repeated call is idempotent.
	if err := rt.AggregateOnce(ctx); err != nil {
		t.Fatalf("AggregateOnce: %v", err)
	}
	if len(publisher.sent) != 2 {
		t.Fatalf("expected 2 contract messages, got %d: %+v", len(publisher.sent), publisher.sent)
	}
	if publisher.sent[0].Topic != TopicTelemetrySummaries || publisher.sent[1].Topic != TopicCostMetrics {
		t.Fatalf("contract topics wrong: %+v", publisher.sent)
	}
	var summary TelemetrySummary
	if err := json.Unmarshal(publisher.sent[0].Payload, &summary); err != nil || summary.SummaryID != "sum-1" {
		t.Fatalf("summary payload wrong: %+v err=%v", summary, err)
	}
	var cost CostMetrics
	if err := json.Unmarshal(publisher.sent[1].Payload, &cost); err != nil || cost.CPUHours != 2 || cost.MemGbHours != 2 || cost.UsageUnknown {
		t.Fatalf("cost payload wrong: %+v err=%v", cost, err)
	}
	if err := rt.AggregateOnce(ctx); err != nil {
		t.Fatalf("second AggregateOnce: %v", err)
	}
	if len(publisher.sent) != 2 {
		t.Fatalf("idempotent aggregation republished: %d", len(publisher.sent))
	}
	// Empty usage provider publishes explicit usageUnknown rows.
	pub2 := &capturingAdapter{}
	rt2, _ := NewRuntime(RuntimeOptions{
		Metrics: metrics, Clock: clock, Status: &AdapterStatusCollector{}, Resolver: resolver,
		Publisher: pub2, Consumer: &fakeTopicConsumer{},
		Summaries: fakeSummaryProvider{summaries: []*TelemetrySummary{{
			Version: "v1", SummaryID: "sum-u", TenantID: "tenant-a", ClusterID: "c1", Namespace: "team-a",
		}}},
		Usage: EmptyUsageProvider{},
	})
	if err := rt2.AggregateOnce(ctx); err != nil {
		t.Fatalf("unknown usage aggregate: %v", err)
	}
	if len(pub2.sent) != 2 || !strings.Contains(string(pub2.sent[1].Payload), `"usageUnknown":true`) {
		t.Fatalf("expected explicit usageUnknown cost row: %+v", pub2.sent)
	}
	// Start runs under context and cancels cleanly without a busy loop on
	// repeated consumer errors.
	failing := &fakeTopicConsumer{err: errors.New("broker unavailable")}
	rt3, _ := NewRuntime(RuntimeOptions{
		Metrics: metrics, Clock: clock, Status: &AdapterStatusCollector{}, Resolver: resolver,
		Publisher: &capturingAdapter{}, Consumer: failing,
		Summaries: fakeSummaryProvider{}, Usage: EmptyUsageProvider{},
		PollInterval: 10 * time.Millisecond, BackoffMax: 100 * time.Millisecond,
		AggregateInterval: time.Hour, VendorInterval: time.Hour, AdapterSync: time.Hour,
	})
	runCtx, cancel := context.WithTimeout(ctx, 35*time.Millisecond)
	defer cancel()
	if err := rt3.Start(runCtx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	calls := atomic.LoadInt32(&failing.calls)
	if calls == 0 {
		t.Fatal("PollOnce never ran during Start")
	}
	if calls > 6 {
		t.Fatalf("runtime appears to busy-loop on errors: %d polls in 35ms", calls)
	}
}

func TestR02RuntimeCollectorSummaryProvider(t *testing.T) {
	ctx := context.Background()
	c := validCollector("s1", "team-a")
	c.Status.Phase = "Ready"
	cl := newFakeClient(t, c)
	scope := &fakeScopeClient{ownership: map[string]NamespaceOwnership{"team-a": {Namespace: "team-a", TenantID: "tenant-a", Mapped: true}}}
	resolver := &AttributionResolver{Client: scope, ClusterID: "c1", EnrichTenantID: true}
	p := &CollectorSummaryProvider{Reader: cl, Resolver: resolver, ClusterID: "c1", Clock: &fakeClocker{t: time.Unix(1000, 0)}}
	start, end := time.Unix(940, 0), time.Unix(1000, 0)
	summaries, err := p.Summaries(ctx, start, end)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("summaries wrong: %+v err=%v", summaries, err)
	}
	s := summaries[0]
	if s.TenantID != "tenant-a" || s.Namespace != "team-a" || s.Counts["collectors"] != 1 || s.Counts["readyCollectors"] != 1 {
		t.Fatalf("summary content wrong: %+v", s)
	}
	// Quarantined/unmapped namespaces are excluded.
	unmapped := validCollector("s2", "unmapped")
	cl2 := newFakeClient(t, unmapped)
	p2 := &CollectorSummaryProvider{Reader: cl2, Resolver: resolver, ClusterID: "c1"}
	if got, _ := p2.Summaries(ctx, start, end); len(got) != 0 {
		t.Fatalf("unmapped namespace must be excluded from summaries: %+v", got)
	}
	if _, err := (&CollectorSummaryProvider{}).Summaries(ctx, start, end); err == nil {
		t.Fatal("nil reader summary provider must error")
	}
}

var (
	_ = appsv1.Deployment{}
	_ = runtime.Object(nil)
	_ = url.URL{}
	_ = bytes.MinRead
	_ = base64.StdEncoding
	_ = fake.NewClientBuilder
	_ = types.NamespacedName{}
	_ = io.Discard
	_ = pkix.Name{}
)
