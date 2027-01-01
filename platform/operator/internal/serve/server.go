// Package serve hosts U1's HTTPS admission/status server and the internal
// metrics/health server.
package serve

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"monitoring.platform.io/operator-core/internal/certs"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// DefaultReloadPeriod is how often the server reconciles the shared TLS Secret
// and renewal window. It is deliberately short so a rotation performed by the
// leader-elected replica is picked up by every serving replica promptly (not
// only on an hourly tick).
const DefaultReloadPeriod = 10 * time.Second

// TLSHandlerServer serves the shared HTTPS endpoints (admission webhook and
// read-only status) using the certificate manager. On startup it ensures a
// valid certificate before listening; if no valid certificate can be obtained
// it never serves plaintext or expired certs (admission stays fail-closed via
// failurePolicy: Fail).
type TLSHandlerServer struct {
	Addr         string
	Handler      http.Handler
	Certs        *certs.Manager
	Clock        ports.Clock
	Metrics      *observability.Metrics
	Log          logr.Logger
	ReloadPeriod time.Duration
	// AfterEnsure is invoked after every successful certificate reconcile
	// (initial issue/reuse and each reload tick), for example to publish the
	// serving CA into the webhook registration's clientConfig.caBundle.
	AfterEnsure func(ctx context.Context, bundle *certs.Bundle) error
}

// Start implements manager.Runnable. It blocks until ctx is cancelled or the
// server fails.
func (s *TLSHandlerServer) Start(ctx context.Context) error {
	if s.Certs == nil {
		return fmt.Errorf("TLSHandlerServer requires a certificate manager")
	}
	if s.Clock == nil {
		s.Clock = ports.RealClock{}
	}
	if s.Metrics == nil {
		s.Metrics = observability.DefaultMetrics()
	}
	bundle, err := s.ensureCertWithRetry(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	s.invokeAfterEnsure(ctx, bundle)
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.Addr, err)
	}
	tlsLn := tls.NewListener(ln, s.Certs.TLSConfig())
	srv := &http.Server{
		Handler:           s.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig:         s.Certs.TLSConfig(),
	}

	rotationDone := make(chan struct{})
	go func() {
		defer close(rotationDone)
		s.rotationLoop(ctx)
	}()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(tlsLn) }()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		<-rotationDone
		return nil
	case serveErr := <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve TLS endpoint: %w", serveErr)
	}
}

func (s *TLSHandlerServer) ensureCertWithRetry(ctx context.Context) (*certs.Bundle, error) {
	backoff := 500 * time.Millisecond
	for {
		if bundle, err := s.Certs.Ensure(ctx); err == nil {
			if s.Log.GetSink() != nil {
				s.Log.Info("webhook TLS certificate ready", "expiry", s.Certs.Expiry().Format(time.RFC3339))
			}
			return bundle, nil
		} else if s.Log.GetSink() != nil {
			s.Log.Error(err, "TLS certificate not ready; admission stays unavailable/fail-closed")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (s *TLSHandlerServer) invokeAfterEnsure(ctx context.Context, bundle *certs.Bundle) {
	if s.AfterEnsure == nil || bundle == nil {
		return
	}
	if err := s.AfterEnsure(ctx, bundle); err != nil && s.Log.GetSink() != nil {
		s.Log.Error(err, "post-ensure certificate hook failed; webhook caBundle may be stale and admission remains fail-closed")
	}
}

func (s *TLSHandlerServer) rotationLoop(ctx context.Context) {
	period := s.ReloadPeriod
	if period <= 0 {
		period = DefaultReloadPeriod
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bundle, err := s.Certs.Ensure(ctx)
			if err != nil {
				if s.Metrics != nil && s.Metrics.CertRotationTotal != nil {
					s.Metrics.CertRotationTotal.WithLabelValues("failure").Inc()
				}
				if s.Log.GetSink() != nil {
					s.Log.Error(err, "certificate reconcile failed; existing valid certificate kept until expiry; admission fails closed after expiry")
				}
				continue
			}
			s.invokeAfterEnsure(ctx, bundle)
		}
	}
}

// ReadinessChecker aggregates readiness conditions for /readyz.
type ReadinessChecker func(ctx context.Context) error

// InternalServer serves /healthz (liveness), /readyz (readiness) and
// /metrics on the internal port 8444 — never exposed on the public workload
// port 8443.
type InternalServer struct {
	Addr      string
	Metrics   http.Handler
	Readiness ReadinessChecker
	Log       logr.Logger
}

// Handler builds the internal HTTP handler.
func (s *InternalServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if s.Readiness != nil {
			if err := s.Readiness(r.Context()); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprintf(w, `{"ready":false,"reason":%q}`+"\n", observability.Redact(err.Error()))
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})
	metricsHandler := s.Metrics
	if metricsHandler == nil {
		metricsHandler = promhttp.Handler()
	}
	mux.Handle("/metrics", metricsHandler)
	return mux
}

// Start implements manager.Runnable.
func (s *InternalServer) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("internal server: %w", err)
	}
}
