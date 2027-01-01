package serve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/operator-core/internal/certs"
	"monitoring.platform.io/operator-core/internal/ports"
)

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }

func newRequest(method, path string) *http.Request {
	return httptest.NewRequest(method, path, nil)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func newReadyCertManager(t *testing.T) (*certs.Manager, *certs.MemoryStore) {
	t.Helper()
	store := certs.NewMemoryStore()
	m, err := certs.NewManager(certs.Options{
		Name:        "operator-webhook-tls",
		ServiceName: "operator-core",
		Namespace:   "monitoring-system",
		Clock:       ports.RealClock{},
		Store:       store,
	})
	if err != nil {
		t.Fatalf("cert manager: %v", err)
	}
	if _, err := m.Ensure(context.Background()); err != nil {
		t.Fatalf("ensure certificate: %v", err)
	}
	return m, store
}

func TestTLSHandlerServerServesHTTPSAndShutsDown(t *testing.T) {
	certMgr, store := newReadyCertManager(t)
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv := &TLSHandlerServer{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}),
		Certs:        certMgr,
		ReloadPeriod: time.Hour,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()

	bundle, _ := store.Load(context.Background(), "operator-webhook-tls")
	pool := x509.NewCertPool()
	if bundle == nil || !pool.AppendCertsFromPEM(bundle.CAPEM) {
		t.Fatal("failed to load CA for TLS verification")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "operator-core.monitoring-system.svc.cluster.local", MinVersion: tls.VersionTLS12}}}
	var resp *http.Response
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = client.Get("https://" + addr + "/")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("HTTPS request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("unexpected response: %d %q", resp.StatusCode, body)
	}
	// Plain HTTP must not be served (TLS only, no plaintext fallback); the
	// server rejects the non-TLS request.
	plainClient := &http.Client{Timeout: 500 * time.Millisecond}
	if plainResp, plainErr := plainClient.Get("http://" + addr + "/"); plainErr == nil {
		_ = plainResp.Body.Close()
		if plainResp.StatusCode == http.StatusOK {
			cancel()
			t.Fatal("plaintext HTTP must not be served")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server returned error after cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down after context cancellation")
	}
}

func TestTLSHandlerServerErrorPaths(t *testing.T) {
	if err := (&TLSHandlerServer{Addr: ":0"}).Start(context.Background()); err == nil {
		t.Fatal("nil certificate manager must error")
	}
	// No valid certificate: retries until context cancelled, returns nil.
	failingStore := certs.NewMemoryStore()
	failingStore.SetSaveError(errors.New("secret denied"))
	certMgr, err := certs.NewManager(certs.Options{Name: "operator-webhook-tls", Store: failingStore, Clock: ports.RealClock{}})
	if err != nil {
		t.Fatalf("cert manager: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	srv := &TLSHandlerServer{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler(), Certs: certMgr}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("cancelled retry loop should return nil, got %v", err)
	}
	// Invalid listen address after successful certificate ensure.
	ready, _ := newReadyCertManager(t)
	bad := &TLSHandlerServer{Addr: "invalid address with spaces", Handler: http.NotFoundHandler(), Certs: ready}
	if err := bad.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "listen on") {
		t.Fatalf("expected listen error, got %v", err)
	}
}

func TestInternalServerHandlers(t *testing.T) {
	s := &InternalServer{Addr: ":0"}
	h := s.Handler()
	// /healthz always 200.
	rec := newRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/healthz"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body.String())
	}
	// /readyz with no checker is ready.
	rec = newRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/readyz"))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz without checker = %d", rec.Code)
	}
	// /readyz with failing checker is 503 and redacts the reason.
	s.Readiness = func(context.Context) error { return fmt.Errorf("cert missing token=topsecret123") }
	rec = newRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/readyz"))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "ready") || strings.Contains(rec.Body.String(), "topsecret123") {
		t.Fatalf("readyz failure = %d %q", rec.Code, rec.Body.String())
	}
	// /metrics is served from the default Prometheus handler.
	rec = newRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/metrics"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatalf("metrics endpoint unexpected: %d", rec.Code)
	}
	// Unknown path is 404.
	rec = newRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/nope"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", rec.Code)
	}
}

func TestInternalServerStartAndShutdown(t *testing.T) {
	addr := freeAddr(t)
	ready := false
	s := &InternalServer{
		Addr: addr,
		Readiness: func(context.Context) error {
			if ready {
				return nil
			}
			return errors.New("not ready yet")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Start(ctx) }()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second}
	deadline := time.Now().Add(2 * time.Second)
	var resp *http.Response
	var err error
	for time.Now().Before(deadline) {
		resp, err = client.Get("http://" + addr + "/healthz")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("internal server did not start: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	ready = true
	readyResp, err := client.Get("http://" + addr + "/readyz")
	if err != nil {
		cancel()
		t.Fatalf("readyz request: %v", err)
	}
	_, _ = io.Copy(io.Discard, readyResp.Body)
	_ = readyResp.Body.Close()
	if readyResp.StatusCode != http.StatusOK {
		t.Fatalf("readyz = %d, want 200", readyResp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("internal server shutdown error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("internal server did not shut down")
	}
	// Bad address returns wrapped error.
	if err := (&InternalServer{Addr: "bad address"}).Start(context.Background()); err == nil || !strings.Contains(err.Error(), "internal server") {
		t.Fatalf("expected internal server listen error, got %v", err)
	}
}
