package monitoring

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

func unrelatedCACertPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(42),
		Subject:               pkix.Name{CommonName: "unrelated-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestAttachValidatorSuccess(t *testing.T) {
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	stack := attachStackWithURL("stack-a", "ns-a", srv.URL)
	secrets := newMemSecretReader(attachCredentialSecret("ns-a", caPEM, map[string]string{
		"grafana": "secreta", "prometheus": "secretp", "loki": "secretl", "tempo": "secrett",
	}))
	validator := &AttachValidator{
		Secrets: secrets,
		Metrics: testMetrics(),
		Clock:   ports.RealClock{},
	}
	res := validator.Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if !res.Valid || res.Status != "Connected" || res.Reason != ReasonAttachReady {
		t.Fatalf("expected valid attach, got %+v", res)
	}
	if len(res.Results) != 4 {
		t.Fatalf("expected 4 probe results, got %d", len(res.Results))
	}
	for _, r := range res.Results {
		if !r.Reachable || r.StatusCode != 200 {
			t.Fatalf("probe result wrong: %+v", r)
		}
	}
	// Custom HTTP client with nil transport is cloned with the probe TLS config.
	validator2 := &AttachValidator{Secrets: secrets, HTTPClient: &http.Client{}, Metrics: testMetrics()}
	if res2 := validator2.Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec}); !res2.Valid {
		t.Fatalf("custom client validation failed: %+v", res2)
	}
	// Custom HTTP client with configured transport is used as-is.
	validator3 := &AttachValidator{Secrets: secrets, HTTPClient: srv.Client(), Metrics: testMetrics()}
	if res3 := validator3.Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec}); !res3.Valid {
		t.Fatalf("server-trusting client validation failed: %+v", res3)
	}
}

func TestAttachValidationFailureModes(t *testing.T) {
	statusSrv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/grafana") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/loki") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// Missing auth on prometheus -> 401.
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	otherCA := unrelatedCACertPEM(t)
	secrets := func(ca []byte, tokens map[string]string) *memSecretReader {
		return newMemSecretReader(attachCredentialSecret("ns-a", ca, tokens))
	}
	fullTokens := map[string]string{"grafana": "g-token", "prometheus": "p-token", "loki": "l-token", "tempo": "t-token"}
	stack := attachStackWithURL("stack-a", "ns-a", statusSrv.URL)
	// Grafana returns 401 -> AuthenticationFailed has priority over other failures.
	val := &AttachValidator{Secrets: secrets(caPEM, fullTokens), Metrics: testMetrics()}
	res := val.Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonAuthenticationFailed {
		t.Fatalf("expected AuthenticationFailed, got %+v", res)
	}
	for _, r := range res.Results {
		if strings.Contains(r.Message, "token") || strings.Contains(r.Message, "-token") {
			t.Fatalf("probe message leaked credential material: %q", r.Message)
		}
		if r.Component == "prometheus" && strings.Contains(r.Message, pSecretValue(fullTokens)) {
			t.Fatalf("probe message leaked token value: %q", r.Message)
		}
	}

	// Only a 503 on loki (others healthy) -> AttachmentUnreachable.
	okSrv, okCA := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/loki") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(200)
	})
	res = validationWith(secrets(okCA, fullTokens)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: attachStackWithURL("stack-a", "ns-a", okSrv.URL).Spec})
	if res.Valid || res.Reason != ReasonAttachUnreachable {
		t.Fatalf("expected AttachmentUnreachable, got %+v", res)
	}

	// HTTP endpoint rejected -> TLSRequired.
	httpSpec := stack.Spec
	httpSpec.Grafana = &v1alpha1.GrafanaComponent{Endpoint: "http://plain.internal:3000"}
	res = validationWith(secrets(caPEM, fullTokens)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: httpSpec})
	if res.Valid || res.Reason != ReasonTLSRequired {
		t.Fatalf("expected TLSRequired, got %+v", res)
	}

	// Invalid spec (managed mode) -> AttachmentInvalid.
	managedSpec := v1alpha1.MonitoringStackSpec{Mode: v1alpha1.MonitoringStackModeManaged}
	res = validationWith(secrets(caPEM, fullTokens)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: managedSpec})
	if res.Valid || res.Reason != ReasonAttachInvalid {
		t.Fatalf("expected AttachmentInvalid, got %+v", res)
	}
	invalidSpec := attachStackWithURL("stack-a", "ns-a", statusSrv.URL).Spec
	invalidSpec.Grafana = &v1alpha1.GrafanaComponent{Endpoint: ""}
	res = validationWith(secrets(caPEM, fullTokens)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: invalidSpec})
	if res.Valid || res.Reason != ReasonAttachInvalid {
		t.Fatalf("missing endpoint must be AttachmentInvalid, got %+v", res)
	}

	// Missing Secret -> SecretUnavailable.
	res = validationWith(newMemSecretReader()).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonSecretUnavailable {
		t.Fatalf("missing secret error = %+v", res)
	}
	// Missing key -> SecretUnavailable; present empty key -> AuthenticationFailed.
	partial := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l"})
	res = validationWith(newMemSecretReader(partial)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonSecretUnavailable {
		t.Fatalf("missing key error = %+v", res)
	}
	emptyVal := attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "", "loki": "l", "tempo": "t"})
	res = validationWith(newMemSecretReader(emptyVal)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonAuthenticationFailed {
		t.Fatalf("empty key error = %+v", res)
	}
	// Invalid ca.crt -> TLSValidationFailed.
	badCA := attachCredentialSecret("ns-a", []byte("not a pem"), fullTokens)
	res = validationWith(newMemSecretReader(badCA)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonTLSValidationFailed {
		t.Fatalf("invalid CA error = %+v", res)
	}
	// Wrong CA -> TLSValidationFailed (hostname/authority verification fails).
	res = validationWith(secrets(otherCA, fullTokens)).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonTLSValidationFailed {
		t.Fatalf("wrong CA error = %+v", res)
	}
	// Secret reader error -> SecretUnavailable.
	errReader := newMemSecretReader()
	errReader.err = context.DeadlineExceeded
	res = validationWith(errReader).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	if res.Valid || res.Reason != ReasonSecretUnavailable {
		t.Fatalf("secret reader error = %+v", res)
	}
	// Nil validator / nil secrets -> SecretUnavailable fail closed.
	if res := (*AttachValidator)(nil).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec}); res.Valid || res.Reason != ReasonSecretUnavailable {
		t.Fatalf("nil validator must fail closed: %+v", res)
	}
	if res := validationWith(nil).Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec}); res.Valid || res.Reason != ReasonSecretUnavailable {
		t.Fatalf("nil secrets must fail closed: %+v", res)
	}
}

func pSecretValue(tokens map[string]string) string { return tokens["prometheus"] }

func validationWith(secrets SecretReader) *AttachValidator {
	return &AttachValidator{Secrets: secrets, Metrics: testMetrics(), Clock: ports.RealClock{}}
}

func TestAttachValidationBoundedTimeout(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
		w.WriteHeader(200)
	})
	stack := attachStackWithURL("stack-a", "ns-a", srv.URL)
	secrets := newMemSecretReader(attachCredentialSecret("ns-a", caPEM, map[string]string{"grafana": "g", "prometheus": "p", "loki": "l", "tempo": "t"}))
	validator := &AttachValidator{
		Secrets:            secrets,
		Metrics:            testMetrics(),
		PerEndpointTimeout: 40 * time.Millisecond,
		TotalTimeout:       200 * time.Millisecond,
	}
	start := time.Now()
	res := validator.Validate(context.Background(), AttachValidationRequest{Namespace: "ns-a", StackName: "stack-a", Spec: stack.Spec})
	elapsed := time.Since(start)
	if res.Valid || res.Reason != ReasonAttachUnreachable {
		t.Fatalf("blocked endpoints must fail unreachable: %+v", res)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("attach validation not bounded: %v", elapsed)
	}
}
