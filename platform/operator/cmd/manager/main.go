// Command manager runs the U1 OperatorCore manager (controllers, discovery,
// lifecycle/upgrade, audit anchoring, admission webhook and read-only status
// endpoint). The same binary supports a webhook-only role for the separate
// admission Deployment.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/admission"
	"monitoring.platform.io/operator-core/internal/audit"
	"monitoring.platform.io/operator-core/internal/certs"
	"monitoring.platform.io/operator-core/internal/controller"
	"monitoring.platform.io/operator-core/internal/discovery"
	"monitoring.platform.io/operator-core/internal/lifecycle"
	"monitoring.platform.io/operator-core/internal/monitoring"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/otel"
	"monitoring.platform.io/operator-core/internal/ports"
	spaudit "monitoring.platform.io/operator-core/internal/securitypolicy/audit"
	spcontroller "monitoring.platform.io/operator-core/internal/securitypolicy/controller"
	spevaluation "monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
	spmetrics "monitoring.platform.io/operator-core/internal/securitypolicy/metrics"
	spspi "monitoring.platform.io/operator-core/internal/securitypolicy/spi"
	spbuiltin "monitoring.platform.io/operator-core/internal/securitypolicy/spi/builtin"
	spstatus "monitoring.platform.io/operator-core/internal/securitypolicy/status"
	spwebhook "monitoring.platform.io/operator-core/internal/securitypolicy/webhook"
	"monitoring.platform.io/operator-core/internal/serve"
	"monitoring.platform.io/operator-core/internal/tenancy"
)

// Options holds process configuration. No secret is ever passed on the command
// line or hardcoded; credentials come from in-cluster ServiceAccount identity.
type Options struct {
	MetricsAddr            string
	WebhookAddr            string
	TenancyAPIAddr         string
	MonitoringAPIAddr      string
	OtelAPIAddr            string
	BrokerBindAddr         string
	BrokerDataDir          string
	BrokerTLSCert          string
	BrokerTLSKey           string
	BrokerTLSCA            string
	Mode                   string
	ProxyListenAddr        string
	ProxyStackName         string
	ProxyStackNamespace    string
	ProxyMode              string
	ProxyConfigPath        string
	ProxyTenancyURL        string
	ProxyTenancyCAFile     string
	ProxyTLSCert           string
	ProxyTLSKey            string
	OperatorNamespace      string
	ServiceName            string
	LeaderElection         bool
	LeaderElectionID       string
	EnableControllers      bool
	EnableWebhook          bool
	OperatorVersion        string
	ClusterID              string
	Environment            string
	ReplicaID              string
	AuditRetentionDays     int
	AuditCompaction        bool
	UseCertManager         bool
	WebhookTimeoutSeconds  int
	AdmissionCacheTTL      time.Duration
	AuditAnchorInterval    time.Duration
	DelegatedEvaluatorNote string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, observability.Redact(err.Error()))
		os.Exit(1)
	}
}

func parseFlags() Options {
	var opts Options
	flag.StringVar(&opts.MetricsAddr, "metrics-bind-address", ":8444", "internal metrics/health listen address")
	flag.StringVar(&opts.WebhookAddr, "webhook-bind-address", ":8443", "HTTPS admission/status listen address")
	flag.StringVar(&opts.TenancyAPIAddr, "tenancy-api-bind-address", ":8445", "HTTPS Contract 8/22/26 tenancy scope API listen address")
	flag.StringVar(&opts.MonitoringAPIAddr, "monitoring-api-bind-address", ":8446", "HTTPS Contract 9 monitoring status API listen address")
	flag.StringVar(&opts.OtelAPIAddr, "otel-api-bind-address", ":8447", "HTTPS Contract 10 otel pipeline status API listen address")
	flag.StringVar(&opts.BrokerBindAddr, "broker-bind-address", ":9092", "offline broker TLS listen address (--mode=offline-broker)")
	flag.StringVar(&opts.BrokerDataDir, "broker-data-dir", "/var/lib/kafka/data", "offline broker persistent data directory")
	flag.StringVar(&opts.BrokerTLSCert, "broker-tls-cert", "/etc/kafka/tls/tls.crt", "offline broker serving certificate file")
	flag.StringVar(&opts.BrokerTLSKey, "broker-tls-key", "/etc/kafka/tls/tls.key", "offline broker serving key file")
	flag.StringVar(&opts.BrokerTLSCA, "broker-tls-ca", "/etc/kafka/tls/ca.crt", "offline broker client CA bundle file")
	flag.StringVar(&opts.Mode, "mode", "manager", "process mode: manager, tenant-query-proxy or offline-broker")
	flag.StringVar(&opts.ProxyListenAddr, "proxy-listen-address", ":8447", "TenantQueryProxy HTTPS listen address")
	flag.StringVar(&opts.ProxyConfigPath, "proxy-config", "/etc/proxy/config.yaml", "TenantQueryProxy config file path")
	flag.StringVar(&opts.ProxyTenancyURL, "proxy-tenancy-url", "https://tenancy-manager.monitoring-system.svc.cluster.local:8443", "TenancyManager Contract 22/26 scope API base URL")
	flag.StringVar(&opts.ProxyTenancyCAFile, "proxy-tenancy-ca-file", "/etc/proxy/tenancy-ca/ca.crt", "CA bundle file verifying the tenancy-manager serving certificate (empty falls back to system roots)")
	flag.StringVar(&opts.ProxyTLSCert, "proxy-tls-cert", "/etc/tls/tls.crt", "TenantQueryProxy serving TLS certificate file")
	flag.StringVar(&opts.ProxyTLSKey, "proxy-tls-key", "/etc/tls/tls.key", "TenantQueryProxy serving TLS private key file")
	flag.StringVar(&opts.OperatorNamespace, "operator-namespace", envDefault("POD_NAMESPACE", "monitoring-system"), "namespace of the operator installation")
	flag.StringVar(&opts.ServiceName, "service-name", "operator-core", "service DNS name for the webhook")
	flag.BoolVar(&opts.LeaderElection, "leader-elect", true, "enable leader election for the controller manager")
	flag.StringVar(&opts.LeaderElectionID, "leader-election-id", "operator-core.monitoring.platform.io", "leader election lease name")
	flag.BoolVar(&opts.EnableControllers, "enable-controllers", true, "run controllers/discovery/lifecycle in this process")
	flag.BoolVar(&opts.EnableWebhook, "enable-webhook", true, "serve the HTTPS admission and status endpoints in this process")
	flag.StringVar(&opts.OperatorVersion, "operator-version", "0.1.0-alpha.1", "operator version reported in status and build manifest")
	flag.StringVar(&opts.ClusterID, "cluster-id", envDefault("CLUSTER_ID", "local-cluster"), "stable cluster identifier (one operator per cluster)")
	flag.StringVar(&opts.Environment, "environment", envDefault("DEPLOYMENT_ENVIRONMENT", "on-prem"), "deployment environment label")
	flag.StringVar(&opts.ReplicaID, "replica-id", envDefault("POD_NAME", ""), "stable replica id for audit segment chains")
	flag.IntVar(&opts.AuditRetentionDays, "audit-retention-days", audit.MinRetentionDays, "audit record retention in days (minimum 90)")
	flag.BoolVar(&opts.AuditCompaction, "audit-compaction", false, "run one-shot U5 audit chain compaction (marker-based) and exit")
	flag.BoolVar(&opts.UseCertManager, "use-cert-manager", false, "use cert-manager-managed certificate secret instead of self-managed rotation")
	flag.IntVar(&opts.WebhookTimeoutSeconds, "webhook-timeout-seconds", v1alpha1.DefaultWebhookTimeout, "admission webhook timeoutSeconds (max 30)")
	flag.DurationVar(&opts.AdmissionCacheTTL, "admission-cache-ttl", 30*time.Second, "bounded admission decision cache TTL")
	flag.DurationVar(&opts.AuditAnchorInterval, "audit-anchor-interval", audit.AnchorSealInterval, "periodic audit anchor sealing interval")
	flag.Parse()
	return opts
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() error {
	opts := parseFlags()
	if opts.ReplicaID == "" {
		host, err := os.Hostname()
		if err != nil || host == "" {
			opts.ReplicaID = observability.NewID("replica")
		} else {
			opts.ReplicaID = host
		}
	}
	logger := observability.NewJSONLogger(os.Stdout, 0)
	ctrl.SetLogger(logger)
	ctx := ctrl.SetupSignalHandler()

	metrics := observability.DefaultMetrics()
	tracer := observability.NewTracerProvider(observability.TracingOptions{
		ServiceName:    "operator-core",
		ServiceVersion: opts.OperatorVersion,
		ClusterID:      opts.ClusterID,
		Environment:    opts.Environment,
		SampleRatio:    0,
	}, nil)
	tracer.Start()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tracer.Shutdown(shutdownCtx)
	}()

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return fmt.Errorf("register client-go scheme: %w", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return fmt.Errorf("register operator-core scheme: %w", err)
	}

	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("load in-cluster Kubernetes config: %w", err)
	}

	if opts.Mode == "offline-broker" {
		return runOfflineBroker(ctx, opts, logger)
	}
	if opts.Mode == "tenant-query-proxy" {
		return runTenantQueryProxy(ctx, opts, scheme, cfg, logger)
	}
	if opts.Mode == "security-policy-webhook" {
		return runSecurityPolicyWebhook(ctx, opts, scheme, cfg, logger, metrics)
	}
	if opts.AuditCompaction {
		return runAuditCompaction(ctx, opts, scheme, cfg, logger)
	}
	if opts.Mode != "" && opts.Mode != "manager" {
		return fmt.Errorf("unsupported --mode %q (expected manager, tenant-query-proxy, offline-broker or security-policy-webhook)", opts.Mode)
	}

	if !opts.EnableControllers {
		return runWebhookOnly(ctx, opts, scheme, cfg, logger, metrics)
	}
	return runManager(ctx, opts, scheme, cfg, logger, metrics)
}

func buildHandler(opts Options, logger logr.Logger, metrics *observability.Metrics, cl client.Client, auditStore ports.AuditStore) *admission.Handler {
	// No concrete U5/U6 policy/vulnerability adapter is imported by core
	// (port/adapter boundary, ADR-0003). U3 MonitoringStack validation wraps
	// U2 tenancy CRD validation, which wraps the fail-closed default
	// evaluator; every other resource still delegates to DenyAllEvaluator
	// until those adapters exist.
	evaluator := otel.NewAdmissionEvaluator(monitoring.NewAdmissionEvaluator(tenancy.NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, cl)))
	handler := admission.NewHandler(admission.Options{
		TimeoutSeconds:  int32(opts.WebhookTimeoutSeconds),
		CacheTTL:        opts.AdmissionCacheTTL,
		CacheMaxEntries: 1024,
		Clock:           ports.RealClock{},
		Metrics:         metrics,
		Logger:          logger.WithName("admission"),
	}, evaluator, auditStore)
	projector := &controller.StatusProjector{
		Client:                cl,
		ClusterID:             opts.ClusterID,
		AggregationAPIVersion: v1alpha1.AggregationAPIVersion,
		OperatorVersion:       opts.OperatorVersion,
		Clock:                 ports.RealClock{},
		CRDObjects:            controller.NewDefaultCRDObjectLister(cl),
	}
	handler.SetStatusProvider(projector)
	return handler
}

// newSecurityPolicySPIRegistry builds the U5 SPI registry with the four
// compiled-in evaluators registered at startup (plan Task 6.1, BR4.1).
func newSecurityPolicySPIRegistry() (*spspi.Registry, error) {
	registry := spspi.NewRegistry()
	for _, evaluator := range []spspi.Evaluator{
		spbuiltin.NewPodSecurityEvaluator(),
		spbuiltin.NewWorkloadAdmissionEvaluator(),
		spbuiltin.NewRegistryAllowlistEvaluator(),
		spbuiltin.NewImageProvenanceEvaluator(),
	} {
		if err := registry.RegisterBuiltin(evaluator); err != nil {
			return nil, fmt.Errorf("register built-in evaluator %s: %w", evaluator.Name(), err)
		}
	}
	return registry, nil
}

// newSecurityPolicyPipeline assembles the U5 evaluation pipeline (cache, SPI
// router, fail-closed wrapper, tenant rate limiter) from the resolved
// OperatorConfig section.
func newSecurityPolicyPipeline(ctx context.Context, logger logr.Logger, cl client.Client, registry *spspi.Registry) (*spevaluation.Pipeline, error) {
	cfg, err := spcontroller.ResolvedSecurityPolicyEngineConfig(ctx, spcontroller.KubeConfigProvider{Client: cl, Name: spcontroller.DefaultOperatorConfigName})
	if err != nil {
		logger.Error(err, "securityPolicyEngine config unreadable; using defaults")
	}
	cache := spevaluation.NewPolicyCache(spevaluation.CacheOptions{Capacity: 1000})
	router := spevaluation.NewRouter(registry)
	var defaultTimeout time.Duration
	var rate spevaluation.RateLimitOptions
	if cfg != nil && cfg.Evaluation != nil {
		defaultTimeout = time.Duration(cfg.Evaluation.DefaultTimeoutSeconds) * time.Second
		rate = spevaluation.RateLimitOptions{
			Mode: cfg.Evaluation.RateLimitMode,
			Now:  time.Now,
		}
		if cfg.Evaluation.TenantRateLimitPerSecond > 0 {
			rate.RatePerSecond = float64(cfg.Evaluation.TenantRateLimitPerSecond)
		}
		if cfg.Evaluation.TenantRateLimitBurst > 0 {
			rate.Burst = int(cfg.Evaluation.TenantRateLimitBurst)
		}
	}
	wrapper := spevaluation.NewFailClosedWrapper(spevaluation.WrapperOptions{
		Router:         router,
		DefaultTimeout: defaultTimeout,
	})
	return spevaluation.NewPipeline(spevaluation.PipelineOptions{
		Cache:    cache,
		Registry: registry,
		Wrapper:  wrapper,
		Limiter:  spevaluation.NewTenantRateLimiter(rate),
		Clock:    ports.RealClock{},
	}), nil
}

// securityPolicyEngineRuntime is the manager-side U5 runnable: secure-by-default
// bootstrap, initial policy cache sync, periodic cache resync and the SPI
// health check loop (plan Tasks 4.1, 6.1; BR3.1).
type securityPolicyEngineRuntime struct {
	client    client.Client
	cache     *spevaluation.PolicyCache
	registry  *spspi.Registry
	metrics   *spmetrics.Metrics
	clusterID string
	log       logr.Logger
}

// Start implements manager.Runnable. It runs after leader election.
func (r *securityPolicyEngineRuntime) Start(ctx context.Context) error {
	configProvider := spcontroller.KubeConfigProvider{Client: r.client, Name: spcontroller.DefaultOperatorConfigName}
	cfg, err := spcontroller.ResolvedSecurityPolicyEngineConfig(ctx, configProvider)
	if err != nil {
		r.log.Error(err, "securityPolicyEngine config unreadable; using defaults")
	}
	// BR3.1: secure-by-default policies are created at install time; existing
	// policies are never overwritten.
	if created, err := spcontroller.EnsureDefaultPolicies(ctx, r.client, cfg); err != nil {
		r.log.Error(err, "secure-by-default policy bootstrap failed")
	} else if len(created) > 0 {
		r.log.Info("created secure-by-default security policies", "policies", strings.Join(created, ","))
	}
	// Initial cache sync + periodic resync (plan Task 4.1).
	if err := spcontroller.SyncPolicyCache(ctx, r.client, r.cache); err != nil {
		r.log.Error(err, "initial security policy cache sync failed")
	}
	resyncCtx, resyncCancel := context.WithCancel(ctx)
	defer resyncCancel()
	go func() {
		_ = spcontroller.RunPolicyCacheResync(resyncCtx, r.client, r.cache, spcontroller.DefaultPolicyCacheResyncPeriod, r.log)
	}()
	// SPI health check loop (spec §8.4, BR4.4).
	interval := spspi.DefaultHealthCheckInterval
	if cfg != nil && cfg.SPI != nil && cfg.SPI.HealthCheckIntervalSeconds > 0 {
		interval = time.Duration(cfg.SPI.HealthCheckIntervalSeconds) * time.Second
	}
	healthLoop := spspi.NewHealthLoop(r.registry, interval)
	if r.metrics != nil {
		healthLoop.SetObserver(r.metrics)
	}
	go func() {
		if err := healthLoop.Run(ctx); err != nil && ctx.Err() == nil {
			r.log.Error(err, "SPI health loop stopped")
		}
	}()
	// Record active policy counts for the gauges (spec §8.1).
	if r.metrics != nil {
		counts := map[string]float64{}
		for _, p := range r.cache.ListActive() {
			counts[string(p.Spec.Scope)+"|"+string(p.Spec.Kind)]++
		}
		for key, n := range counts {
			scope, kind, _ := strings.Cut(key, "|")
			r.metrics.SetActivePolicies(scope, kind, n)
		}
	}
	r.log.Info("security policy engine runtime started", "clusterId", r.clusterID)
	return nil
}

// setupSecurityPolicyEngine wires the U5 SecurityPolicyEngine controllers and
// runtime into the manager (plan Tasks 2.1-2.3).
func setupSecurityPolicyEngine(ctx context.Context, mgr ctrl.Manager, opts Options, logger logr.Logger, cl client.Client, directClient client.Client) error {
	registry, err := newSecurityPolicySPIRegistry()
	if err != nil {
		return err
	}
	pipeline, err := newSecurityPolicyPipeline(ctx, logger, cl, registry)
	if err != nil {
		return err
	}
	u5Metrics := spmetrics.DefaultMetrics()
	configProvider := spcontroller.KubeConfigProvider{Client: cl, Name: spcontroller.DefaultOperatorConfigName}
	registration := &spcontroller.RegistrationManager{
		Client:      directClient,
		CABundleRef: spcontroller.StaticCABundleRef(spcontroller.DefaultSecurityPolicyCABundleRef),
	}
	if err := (&spcontroller.SecurityPolicyReconciler{
		Client:       cl,
		Cache:        pipeline.Cache(),
		Registration: registration,
		Config:       configProvider,
		Clock:        ports.RealClock{},
		Log:          logger.WithName("securitypolicy"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup SecurityPolicy controller: %w", err)
	}
	if err := (&spcontroller.SecurityPolicyEvaluatorReconciler{
		Client:   cl,
		Registry: registry,
		Clock:    ports.RealClock{},
		Log:      logger.WithName("securitypolicyevaluator"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup SecurityPolicyEvaluator controller: %w", err)
	}
	if err := (&spcontroller.WebhookRegistrationReconciler{
		Client:       cl,
		Registration: registration,
		Config:       configProvider,
		Clock:        ports.RealClock{},
		Log:          logger.WithName("securitypolicy-webhook-registration"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup security policy webhook registration controller: %w", err)
	}
	if err := mgr.Add(&securityPolicyEngineRuntime{
		client:    directClient,
		cache:     pipeline.Cache(),
		registry:  registry,
		metrics:   u5Metrics,
		clusterID: opts.ClusterID,
		log:       logger.WithName("securitypolicy-runtime"),
	}); err != nil {
		return fmt.Errorf("add security policy engine runtime: %w", err)
	}
	return nil
}

func buildCertManager(opts Options, logger logr.Logger, metrics *observability.Metrics, cl client.Client, canRotate func() bool) (*certs.Manager, error) {
	// The shared serving certificate covers both the admission/status service
	// (operator-core) and the dedicated tenancy scope API service
	// (tenancy-manager:8443 -> pod port 8445).
	extraDNS := []string{
		fmt.Sprintf("tenancy-manager.%s.svc", opts.OperatorNamespace),
		fmt.Sprintf("tenancy-manager.%s.svc.cluster.local", opts.OperatorNamespace),
	}
	return certs.NewManager(certs.Options{
		Name:               "operator-webhook-tls",
		ServiceName:        opts.ServiceName,
		Namespace:          opts.OperatorNamespace,
		DNSNames:           extraDNS,
		Clock:              ports.RealClock{},
		Store:              certs.NewKubeStore(cl, opts.OperatorNamespace),
		Metrics:            metrics,
		UseCertManager:     opts.UseCertManager,
		CertManagerPresent: certs.DetectCertManager(cl),
		CanRotate:          canRotate,
	})
}

// buildMonitoringCertManager wires the production per-stack certificate
// issuer/rotator (RD-5) used by the MonitoringStack reconciler. It writes the
// CA and per-component leaf Secrets through the direct (uncached) client and
// never logs certificate material.
func buildMonitoringCertManager(cl client.Client, metrics *monitoring.Metrics, log logr.Logger) monitoring.StackCertManager {
	return &monitoring.LocalStackCertManager{
		Client:  cl,
		Clock:   ports.RealClock{},
		Metrics: metrics,
		Log:     log,
	}
}

// leaderElectedRotationGate only permits self-managed certificate rotation on
// the replica that holds the controller manager leader election lease (or when
// leader election is disabled, where controller-runtime closes Elected
// immediately). Non-leaders reload the shared TLS Secret instead of racing to
// write a different CA.
func leaderElectedRotationGate(elected <-chan struct{}) func() bool {
	return func() bool {
		select {
		case <-elected:
			return true
		default:
			return false
		}
	}
}

func sharedMux(handler *admission.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc(v1alpha1.AdmissionPath, handler.ServeAdmission)
	mux.HandleFunc(v1alpha1.OperatorStatusPath, handler.ServeStatus)
	return mux
}

// sharedMuxWithInstrumentation adds the U4 auto-instrumentation mutating
// webhook route (U1-owned mutating webhook configuration
// operator-core-instrumentation, U4 mutation evaluator in-process).
func sharedMuxWithInstrumentation(handler *admission.Handler, mutate http.Handler) *http.ServeMux {
	mux := sharedMux(handler)
	if mutate != nil {
		mux.Handle(otel.InstrumentationWebhookPath, mutate)
	}
	return mux
}

// dynamicTenancyScopeClient re-reads the operator CA bundle on each scope call
// so the runtime attribution client works once U1 issues/rotates
// operator-webhook-tls after manager start (fail closed into quarantine when
// the CA or API is unavailable).
type dynamicTenancyScopeClient struct {
	baseURL    string
	token      string
	timeout    time.Duration
	caProvider func(ctx context.Context) ([]byte, error)
}

func (c *dynamicTenancyScopeClient) build(ctx context.Context) (*otel.HTTPTenancyScopeClient, error) {
	var caPEM []byte
	if c.caProvider != nil {
		if b, err := c.caProvider(ctx); err == nil {
			caPEM = b
		}
	}
	return otel.NewHTTPScopeClient(c.baseURL, c.token, caPEM, c.timeout)
}

func (c *dynamicTenancyScopeClient) NamespaceOwnership(ctx context.Context, namespace string) (otel.NamespaceOwnership, error) {
	client, err := c.build(ctx)
	if err != nil {
		return otel.NamespaceOwnership{}, err
	}
	return client.NamespaceOwnership(ctx, namespace)
}

func (c *dynamicTenancyScopeClient) TenantScope(ctx context.Context, tenantID string) (otel.TenantScope, error) {
	client, err := c.build(ctx)
	if err != nil {
		return otel.TenantScope{}, err
	}
	return client.TenantScope(ctx, tenantID)
}

// buildOtelAttributionResolver builds the U2 Contract 22/26 scope client using
// the projected ServiceAccount token and the operator CA bundle reloaded on
// use. Failures fail closed into quarantine in AttributionResolver.
func buildOtelAttributionResolver(opts Options, directClient client.Client, logger logr.Logger) *otel.AttributionResolver {
	ns := opts.OperatorNamespace
	if ns == "" {
		ns = "monitoring-system"
	}
	tokenBytes, _ := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/token")
	scopeClient := &dynamicTenancyScopeClient{
		baseURL:    "https://tenancy-manager." + ns + ".svc.cluster.local:8443",
		token:      strings.TrimSpace(string(tokenBytes)),
		timeout:    2 * time.Second,
		caProvider: tenancyCAProvider(directClient, ns),
	}
	return &otel.AttributionResolver{
		Client: scopeClient, ClusterID: opts.ClusterID, EnrichTenantID: true,
		Metrics: otel.DefaultMetrics(), Clock: ports.RealClock{},
	}
}

// buildOtelRuntime builds the U4 runtime runnable (streaming adapters,
// Contract 20/23 ingestion, Contract 19/21 aggregation/publishing and live
// C10-A1 adapter status sources) for the shared manager.
func buildOtelRuntime(opts Options, logger logr.Logger, cl client.Reader, directClient client.Client, otelMetrics *otel.Metrics, status *otel.AdapterStatusCollector) (*otel.Runtime, error) {
	resolver := buildOtelAttributionResolver(opts, directClient, logger)
	if status == nil {
		status = &otel.AdapterStatusCollector{Metrics: otelMetrics}
	}
	return otel.NewRuntime(otel.RuntimeOptions{
		Namespace:       opts.OperatorNamespace,
		ClusterID:       opts.ClusterID,
		BrokerEndpoint:  otel.BrokerFQDN + ":9092",
		Reader:          cl,
		Secrets:         otel.KubeSecretResolver{Client: directClient},
		Metrics:         otelMetrics,
		Clock:           ports.RealClock{},
		Log:             logger.WithName("otel-runtime"),
		Status:          status,
		Resolver:        resolver,
		Summaries:       &otel.CollectorSummaryProvider{Reader: cl, Resolver: resolver, ClusterID: opts.ClusterID, Clock: ports.RealClock{}},
		Usage:           otel.EmptyUsageProvider{},
		VendorDiscovery: otel.KubeVendorDiscovery{Reader: cl},
	})
}

// runOfflineBroker runs the operator-core image as the monitoring-kafka
// offline broker (`--mode=offline-broker`): TLS/mTLS framed-JSON produce/fetch
// endpoint backed by the 50Gi PVC data directory.
func runOfflineBroker(ctx context.Context, opts Options, logger logr.Logger) error {
	cert, err := tls.LoadX509KeyPair(opts.BrokerTLSCert, opts.BrokerTLSKey)
	if err != nil {
		return fmt.Errorf("load offline broker serving certificate: %w", err)
	}
	caPEM, err := os.ReadFile(opts.BrokerTLSCA)
	if err != nil {
		return fmt.Errorf("read offline broker client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("offline broker client CA bundle is invalid")
	}
	broker := otel.NewOfflineBroker(otel.OfflineBrokerConfig{
		Addr:      opts.BrokerBindAddr,
		DataDir:   opts.BrokerDataDir,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert},
		Log:       logger.WithName("offline-broker"),
	})
	return broker.Start(ctx)
}

func buildInstrumentationWebhook(cl client.Reader, opts Options, logger logr.Logger, metrics *otel.Metrics) *otel.InstrumentationWebhook {
	return &otel.InstrumentationWebhook{
		Data: otel.KubeInstrumentationDataReader{
			Reader:          cl,
			AllowlistNS:     opts.OperatorNamespace,
			AllowlistCMName: otel.DefaultImageConfigMap,
		},
		Metrics: metrics,
		Log:     logger.WithName("otel-mutation"),
	}
}

func internalReadiness(certMgr *certs.Manager, handler *admission.Handler, cacheReady func(context.Context) error) serve.ReadinessChecker {
	return func(ctx context.Context) error {
		if certMgr == nil || !certMgr.Ready() {
			return fmt.Errorf("webhook TLS certificate is not ready")
		}
		if !handler.Tracker().AuditHealthy() {
			return fmt.Errorf("audit writer is unhealthy; admission fails closed")
		}
		if cacheReady != nil {
			if err := cacheReady(ctx); err != nil {
				return err
			}
		}
		return nil
	}
}

// managerCacheOptions registers the U3 metadata-only cache transforms
// (PD-3, NFR10.1): Pods retain ObjectMeta + spec.nodeName + status.phase;
// Nodes/Namespaces retain metadata; workloads retain metadata + replica
// counts. This keeps the 500-node/15k-pod manager memory budget bounded while
// discovery and starter dashboards still see the fields they use.
func managerCacheOptions() cache.Options {
	return cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&corev1.Pod{}:         {Transform: monitoring.PodCacheTransform},
			&corev1.Node{}:        {Transform: monitoring.MetadataOnlyTransform},
			&corev1.Namespace{}:   {Transform: monitoring.MetadataOnlyTransform},
			&appsv1.Deployment{}:  {Transform: monitoring.WorkloadCacheTransform},
			&appsv1.StatefulSet{}: {Transform: monitoring.WorkloadCacheTransform},
			&appsv1.DaemonSet{}:   {Transform: monitoring.WorkloadCacheTransform},
		},
	}
}

func runManager(ctx context.Context, opts Options, scheme *runtime.Scheme, cfg *rest.Config, logger logr.Logger, metrics *observability.Metrics) error {
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                  scheme,
		Cache:                   managerCacheOptions(),
		Metrics:                 metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:  "0",
		LeaderElection:          opts.LeaderElection,
		LeaderElectionID:        opts.LeaderElectionID,
		LeaderElectionNamespace: opts.OperatorNamespace,
	})
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}
	cl := mgr.GetClient()
	directClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create direct Kubernetes client: %w", err)
	}
	// Named Secrets/ConfigMaps are read/written through the uncached direct
	// client: RBAC deliberately grants no cluster-wide list/watch on Secrets
	// (resourceNames-scoped get/update only), so a cache-backed read would try
	// to start an informer and fail.
	kubeStore := audit.NewKubeStore(directClient)
	recorder, err := audit.NewRecorder(audit.RecorderConfig{
		ReplicaID:     opts.ReplicaID,
		Clock:         ports.RealClock{},
		Store:         kubeStore,
		Metrics:       metrics,
		RetentionDays: opts.AuditRetentionDays,
	})
	if err != nil {
		return fmt.Errorf("create audit recorder: %w", err)
	}
	handler := buildHandler(opts, logger, metrics, cl, recorder)
	certMgr, err := buildCertManager(opts, logger, metrics, directClient, leaderElectedRotationGate(mgr.Elected()))
	if err != nil {
		return err
	}

	if err := (&controller.ManagedClusterReconciler{
		Client:        cl,
		Recorder:      mgr.GetEventRecorderFor("operator-core-managedcluster"),
		Clock:         ports.RealClock{},
		Metrics:       metrics,
		Log:           logger.WithName("managedcluster"),
		PausedChecker: lifecycle.PausedChecker(cl),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup ManagedCluster controller: %w", err)
	}
	if err := (&discovery.Reconciler{
		Client:   cl,
		Clock:    ports.RealClock{},
		Metrics:  metrics,
		Log:      logger.WithName("discovery"),
		Recorder: mgr.GetEventRecorderFor("operator-core-discovery"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup discovery controller: %w", err)
	}
	if err := (&lifecycle.OperatorConfigReconciler{
		Client:   cl,
		Recorder: mgr.GetEventRecorderFor("operator-core-lifecycle"),
		Clock:    ports.RealClock{},
		Audit:    recorder,
		Metrics:  metrics,
		Log:      logger.WithName("lifecycle"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup OperatorConfig controller: %w", err)
	}
	if err := (&lifecycle.UpgradeReconciler{
		Client:   cl,
		Recorder: mgr.GetEventRecorderFor("operator-core-upgrade"),
		Clock:    ports.RealClock{},
		Audit:    recorder,
		Metrics:  metrics,
		Log:      logger.WithName("upgrade"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup UpgradeRecord controller: %w", err)
	}

	// U2 TenancyManager: reconcilers, ownership index, quota/rate enforcer and
	// the dedicated Contract 8/22/26 tenant-scope API.
	tenancyMetrics := tenancy.DefaultMetrics()
	tenancyIndex := tenancy.NewIndex()
	tenancyEnforcer := tenancy.NewEnforcer(ports.RealClock{}, nil)
	if err := (&tenancy.TenantReconciler{
		Client:         cl,
		Recorder:       mgr.GetEventRecorderFor("tenancy-tenant"),
		Clock:          ports.RealClock{},
		Metrics:        tenancyMetrics,
		Log:            logger.WithName("tenancy-tenant"),
		Index:          tenancyIndex,
		Enforcer:       tenancyEnforcer,
		ErasureHandoff: tenancy.LoggingErasureHandoff{Log: logger.WithName("tenancy-erasure-handoff")},
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup Tenant controller: %w", err)
	}
	if err := (&tenancy.NamespaceMappingReconciler{
		Client:   cl,
		Recorder: mgr.GetEventRecorderFor("tenancy-namespacemapping"),
		Clock:    ports.RealClock{},
		Metrics:  tenancyMetrics,
		Log:      logger.WithName("tenancy-namespacemapping"),
		Index:    tenancyIndex,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup NamespaceMapping controller: %w", err)
	}
	if err := (&tenancy.EbpfAgentPolicyReconciler{
		Client:   cl,
		Recorder: mgr.GetEventRecorderFor("tenancy-ebpfagentpolicy"),
		Clock:    ports.RealClock{},
		Metrics:  tenancyMetrics,
		Log:      logger.WithName("tenancy-ebpfagentpolicy"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup EbpfAgentPolicy controller: %w", err)
	}
	kubeClient, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("create Kubernetes clientset for tenancy authorizer: %w", err)
	}
	scopeAPI := tenancy.NewScopeAPI(
		tenancy.NewKubeScopeProvider(directClient),
		tenancy.NewKubeAuthorizer(kubeClient),
		tenancyMetrics,
	)

	// U4 OTelPipeline: OTelCollector/Instrumentation/BatchJob controllers,
	// offline broker/CA helpers, Contract 10 status API (pod :8447 behind
	// Service otel-pipeline:8443 -> 8447) and the U1-owned instrumentation
	// mutating webhook evaluator.
	otelMetrics := otel.DefaultMetrics()
	otelCertMgr, err := otel.NewStatusCertManager(directClient, opts.OperatorNamespace, metrics, opts.UseCertManager, leaderElectedRotationGate(mgr.Elected()))
	if err != nil {
		return fmt.Errorf("create otel status certificate manager: %w", err)
	}
	batchSettings, berr := otel.LoadBatchBackendSettings(ctx, directClient, opts.OperatorNamespace)
	if berr != nil {
		logger.Error(berr, "failed to load operator-otel-config batch backend settings; using defaults")
		batchSettings = &otel.BatchBackendSettings{}
	}
	otelDLQ := otel.NewDLQ(256, otelMetrics)
	otelRunner := otel.NewBatchJobRunner(otel.NewBatchBackendRegistry(), ports.RealClock{}, otelMetrics, otelDLQ)
	otelRunner.Resolver = &otel.BatchBackendResolver{
		Settings:          batchSettings,
		Secrets:           otel.KubeSecretResolver{Client: directClient},
		Reader:            directClient,
		OperatorNamespace: opts.OperatorNamespace,
	}
	otelStatusCollector := &otel.AdapterStatusCollector{Metrics: otelMetrics}
	otelRuntime, err := buildOtelRuntime(opts, logger, cl, directClient, otelMetrics, otelStatusCollector)
	if err != nil {
		return fmt.Errorf("build otel runtime: %w", err)
	}
	otelCollectorReconciler := &otel.OTelCollectorReconciler{
		Client:       cl,
		DirectClient: directClient,
		Recorder:     mgr.GetEventRecorderFor("operator-core-otel-collector"),
		Clock:        ports.RealClock{},
		Metrics:      otelMetrics,
		Log:          logger.WithName("otel-collector"),
		Options: func(_ context.Context, c *v1alpha1.OTelCollector) otel.RenderOptions {
			return otel.RenderOptions{Namespace: c.Namespace, ClusterID: opts.ClusterID}
		},
	}
	if err := otelCollectorReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup OTelCollector controller: %w", err)
	}
	otelInstrumentationReconciler := &otel.InstrumentationReconciler{
		Client:    cl,
		Recorder:  mgr.GetEventRecorderFor("operator-core-otel-instrumentation"),
		Clock:     ports.RealClock{},
		Metrics:   otelMetrics,
		Log:       logger.WithName("otel-instrumentation"),
		Workloads: otel.KubeWorkloadLister{Reader: cl},
		AllowlistProvider: func(ctx context.Context) (*otel.Allowlist, error) {
			return otel.LoadSupportedImages(ctx, directClient, opts.OperatorNamespace, otel.DefaultImageConfigMap)
		},
	}
	if err := otelInstrumentationReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup Instrumentation controller: %w", err)
	}
	otelBatchReconciler := &otel.BatchJobReconciler{
		Client:   cl,
		Recorder: mgr.GetEventRecorderFor("operator-core-otel-batchjob"),
		Clock:    ports.RealClock{},
		Metrics:  otelMetrics,
		Log:      logger.WithName("otel-batchjob"),
		Runner:   otelRunner,
	}
	if err := otelBatchReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup BatchJob controller: %w", err)
	}
	if err := mgr.Add(otelRuntime); err != nil {
		return fmt.Errorf("add otel runtime runnable: %w", err)
	}
	otelStatusAPI := otel.NewStatusAPI(
		&otel.KubeStatusProvider{Reader: cl, Adapters: otelRuntime.StatusSource()},
		otel.NewKubeStatusAuthorizer(kubeClient),
		otelMetrics,
	)
	otelStatusAPI.Logger = logger.WithName("otel-status-api")
	if opts.OtelAPIAddr != "" && opts.OtelAPIAddr != "0" {
		if err := mgr.Add(&serve.TLSHandlerServer{
			Addr:    opts.OtelAPIAddr,
			Handler: otelStatusAPI.Handler(),
			Certs:   otelCertMgr,
			Metrics: metrics,
			Log:     logger.WithName("otel-status-server"),
		}); err != nil {
			return fmt.Errorf("add otel status TLS server: %w", err)
		}
	}
	if err := mgr.Add(&otel.CertExpiryReporter{
		Reader:       directClient,
		Namespace:    opts.OperatorNamespace,
		StatusExpiry: otelCertMgr.Expiry,
		Metrics:      otelMetrics,
		Clock:        ports.RealClock{},
		Log:          logger.WithName("otel-cert-expiry"),
	}); err != nil {
		return fmt.Errorf("add otel cert expiry reporter: %w", err)
	}
	if err := mgr.Add(&otel.KafkaCASyncer{
		Client:           directClient,
		SourceNS:         opts.OperatorNamespace,
		TargetNamespaces: []string{opts.OperatorNamespace},
	}); err != nil {
		return fmt.Errorf("add kafka CA syncer: %w", err)
	}
	otelMutationWebhook := buildInstrumentationWebhook(directClient, opts, logger, otelMetrics)

	// U3 MonitoringStackManager: controller, bounded external I/O executor,
	// Grafana provisioning, alerting rules/Alertmanager ConfigMaps, the
	// TenantQueryProxy workload and the Contract 9 TLS status API (pod :8446
	// behind Service monitoring-stack-manager:8443 -> 8446).
	monMetrics := monitoring.DefaultMetrics()
	monitoringCertMgr, err := monitoring.NewStatusCertManager(directClient, opts.OperatorNamespace, metrics, opts.UseCertManager, leaderElectedRotationGate(mgr.Elected()))
	if err != nil {
		return fmt.Errorf("create monitoring status certificate manager: %w", err)
	}
	monitoringSecretReader := monitoring.ClientSecretReader{Reader: directClient}
	settingsProvider := func(ctx context.Context) (monitoring.OperatorSettings, error) {
		return monitoring.LoadOperatorSettings(ctx, directClient, opts.OperatorNamespace, monitoring.DefaultStackConfigMapName)
	}
	monitoringReconciler := &monitoring.MonitoringStackReconciler{
		Client:       cl,
		DirectClient: directClient,
		Recorder:     mgr.GetEventRecorderFor("monitoring-stack"),
		Clock:        ports.RealClock{},
		Metrics:      monMetrics,
		Log:          logger.WithName("monitoring-stack"),
		AttachValidator: &monitoring.AttachValidator{
			Secrets: monitoringSecretReader,
			Metrics: monMetrics,
			Clock:   ports.RealClock{},
		},
		Alerting: &monitoring.AlertingManager{
			Client:   directClient,
			Clock:    ports.RealClock{},
			Metrics:  monMetrics,
			Recorder: mgr.GetEventRecorderFor("monitoring-stack-alerting"),
			Log:      logger.WithName("monitoring-alerting"),
		},
		Catalog: &monitoring.CatalogReconciler{
			ClientFactory: func(ctx context.Context, stack *v1alpha1.MonitoringStack) (monitoring.GrafanaClient, error) {
				return monitoring.NewGrafanaClientForStack(ctx, stack, monitoringSecretReader)
			},
			Metrics:  monMetrics,
			Recorder: mgr.GetEventRecorderFor("monitoring-stack-catalog"),
		},
		CertManager:       buildMonitoringCertManager(directClient, monMetrics, logger.WithName("monitoring-stack-certs")),
		CacheReady:        mgr.GetCache(),
		SecretReader:      monitoringSecretReader,
		DiscoveryReader:   cl,
		SettingsProvider:  settingsProvider,
		TenancyCAProvider: tenancyCAProvider(directClient, opts.OperatorNamespace),
	}
	monExecutor := monitoring.NewExecutor(monitoring.ExecutorOptions{
		Metrics:     monMetrics,
		Log:         logger.WithName("monitoring-executor"),
		OnSaturated: monitoringReconciler.HandleExternalQueueSaturated,
	})
	monitoringReconciler.Executor = monExecutor
	// Alerting reloads are HTTP calls to Prometheus/Mimir/Alertmanager and run
	// on the same bounded external I/O executor.
	monitoringReconciler.Alerting.ReloadClient = &monitoring.ExecutorReloadClient{
		Executor: monExecutor,
		Timeout:  15 * time.Second,
		ReloadFunc: func(jctx context.Context, stack *v1alpha1.MonitoringStack, component string) error {
			if stack == nil {
				return fmt.Errorf("reload requires a MonitoringStack")
			}
			if component == monitoring.ComponentPrometheus && stack.Spec.EffectivePrometheusBackend() == v1alpha1.PrometheusBackendMimir {
				// Mimir has no HTTP lifecycle reload; the controller stamps a
				// deterministic alerting-config-hash rollout annotation on the
				// Mimir StatefulSet when applied rules/Alertmanager config change.
				return nil
			}
			var caPEM []byte
			if sec, serr := monitoringSecretReader.GetSecret(jctx, stack.Namespace, monitoring.StackCASecretName(stack.Name)); serr == nil && sec != nil {
				caPEM = sec.Data["ca.crt"]
			}
			tlsCfg, terr := monitoring.TLSConfigWithCA(caPEM)
			if terr != nil {
				return terr
			}
			reload := &monitoring.HTTPReloadClient{
				ComponentURLs: map[string]string{
					component: fmt.Sprintf("https://%s.%s.svc.cluster.local:8446", monitoring.ComponentServiceName(stack.Name, component), stack.Namespace),
				},
				Client: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}},
			}
			return reload.Reload(jctx, stack, component)
		},
	}
	if err := mgr.Add(monExecutor); err != nil {
		return fmt.Errorf("add monitoring external I/O executor: %w", err)
	}
	if err := mgr.Add(&monitoring.CertExpiryReporter{
		Expiry:  monitoringCertMgr.Expiry,
		Metrics: monMetrics,
		Clock:   ports.RealClock{},
		Log:     logger.WithName("monitoring-cert-expiry"),
	}); err != nil {
		return fmt.Errorf("add monitoring cert expiry reporter: %w", err)
	}
	if err := monitoringReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup MonitoringStack controller: %w", err)
	}
	statusAPI := monitoring.NewStatusAPI(
		&monitoring.KubeStatusProvider{Reader: cl},
		monitoring.NewKubeStatusAuthorizer(kubeClient),
		monMetrics,
	)
	statusAPI.Logger = logger.WithName("monitoring-status-api")
	if opts.MonitoringAPIAddr != "" && opts.MonitoringAPIAddr != "0" {
		if err := mgr.Add(&serve.TLSHandlerServer{
			Addr:    opts.MonitoringAPIAddr,
			Handler: statusAPI.Handler(),
			Certs:   monitoringCertMgr,
			Metrics: metrics,
			Log:     logger.WithName("monitoring-status-server"),
		}); err != nil {
			return fmt.Errorf("add monitoring status TLS server: %w", err)
		}
	}

	keyStore := audit.NewKubeKeyStore(directClient, opts.OperatorNamespace)
	signer, err := keyStore.EnsureSigner(ctx)
	if err != nil {
		return fmt.Errorf("ensure persistent audit anchor signing key: %w", err)
	}
	anchorer := &audit.Anchorer{Store: kubeStore, Clock: ports.RealClock{}, Signer: signer, Metrics: metrics}
	if err := mgr.Add(&audit.AnchorRunnable{Anchorer: anchorer, Interval: opts.AuditAnchorInterval, Log: logger.WithName("audit-anchor")}); err != nil {
		return fmt.Errorf("add audit anchor runnable: %w", err)
	}

	if opts.EnableWebhook {
		caPublisher := certs.NewWebhookCAPublisher(directClient, certs.DefaultWebhookConfigurationName)
		caPublisher.Clock = ports.RealClock{}
		if err := mgr.Add(&serve.TLSHandlerServer{
			Addr:    opts.WebhookAddr,
			Handler: sharedMuxWithInstrumentation(handler, otelMutationWebhook),
			Certs:   certMgr,
			Metrics: metrics,
			Log:     logger.WithName("webhook-server"),
			AfterEnsure: func(ctx context.Context, bundle *certs.Bundle) error {
				_, err := caPublisher.Publish(ctx, bundle.CAPEM)
				return err
			},
		}); err != nil {
			return fmt.Errorf("add TLS handler server: %w", err)
		}
		if err := mgr.Add(&certs.WebhookCABundleSyncer{
			Certs:              certMgr,
			Publisher:          caPublisher,
			Client:             directClient,
			Recorder:           mgr.GetEventRecorderFor("operator-core-webhook-ca"),
			Clock:              ports.RealClock{},
			OperatorConfigName: certs.DefaultOperatorConfigName,
			Log:                logger.WithName("webhook-ca"),
		}); err != nil {
			return fmt.Errorf("add webhook CA bundle syncer: %w", err)
		}
		if err := mgr.Add(&serve.InternalServer{
			Addr:    opts.MetricsAddr,
			Metrics: promhttp.Handler(),
			Readiness: internalReadiness(certMgr, handler, func(context.Context) error {
				if !mgr.GetCache().WaitForCacheSync(context.Background()) {
					return fmt.Errorf("informer caches not synced")
				}
				return nil
			}),
			Log: logger.WithName("internal-server"),
		}); err != nil {
			return fmt.Errorf("add internal server: %w", err)
		}
	}
	if opts.TenancyAPIAddr != "" && opts.TenancyAPIAddr != "0" {
		// Dedicated tenancy-manager TLS listener on pod port 8445: the U1
		// internal metrics/health server already binds 8444, so the
		// tenancy-manager Service keeps contracted port 8443 and targets 8445.
		if err := mgr.Add(&serve.TLSHandlerServer{
			Addr:    opts.TenancyAPIAddr,
			Handler: scopeAPI.Handler(),
			Certs:   certMgr,
			Metrics: metrics,
			Log:     logger.WithName("tenancy-api-server"),
		}); err != nil {
			return fmt.Errorf("add tenancy API TLS server: %w", err)
		}
	}

	// U5 SecurityPolicyEngine: SecurityPolicy/SecurityPolicyEvaluator/
	// webhook-registration controllers, secure-by-default bootstrap, policy
	// cache sync/resync and the SPI health check loop.
	if err := setupSecurityPolicyEngine(ctx, mgr, opts, logger, cl, directClient); err != nil {
		return fmt.Errorf("setup security policy engine: %w", err)
	}

	// Health checks are also registered for environments using the manager's
	// own probe server.
	_ = mgr.AddHealthzCheck("healthz", healthz.Ping)
	_ = mgr.AddReadyzCheck("readyz", func(*http.Request) error {
		if !certMgr.Ready() {
			return fmt.Errorf("certificate not ready")
		}
		return nil
	})
	_ = mgr.AddReadyzCheck("monitoring-api", func(*http.Request) error {
		if opts.MonitoringAPIAddr == "" || opts.MonitoringAPIAddr == "0" {
			return nil
		}
		if !monitoringCertMgr.Ready() {
			return fmt.Errorf("monitoring status certificate not ready")
		}
		return nil
	})
	_ = mgr.AddReadyzCheck("otel-api", func(*http.Request) error {
		if opts.OtelAPIAddr == "" || opts.OtelAPIAddr == "0" {
			return nil
		}
		if !otelCertMgr.Ready() {
			return fmt.Errorf("otel status certificate not ready")
		}
		return nil
	})

	logger.Info("starting operator-core manager", "version", opts.OperatorVersion, "clusterId", opts.ClusterID, "leaderElection", opts.LeaderElection)
	if err := mgr.Start(ctx); err != nil {
		return fmt.Errorf("manager stopped with error: %w", err)
	}
	return nil
}

func runWebhookOnly(ctx context.Context, opts Options, scheme *runtime.Scheme, cfg *rest.Config, logger logr.Logger, metrics *observability.Metrics) error {
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}
	kubeStore := audit.NewKubeStore(cl)
	recorder, err := audit.NewRecorder(audit.RecorderConfig{
		ReplicaID:     opts.ReplicaID,
		Clock:         ports.RealClock{},
		Store:         kubeStore,
		Metrics:       metrics,
		RetentionDays: opts.AuditRetentionDays,
	})
	if err != nil {
		return fmt.Errorf("create audit recorder: %w", err)
	}
	handler := buildHandler(opts, logger, metrics, cl, recorder)
	otelMutationWebhook := buildInstrumentationWebhook(cl, opts, logger, otel.DefaultMetrics())
	// The webhook-only role never rotates the shared TLS Secret: the
	// leader-elected manager role owns rotation and this replica reloads the
	// shared Secret on its short reconcile loop.
	certMgr, err := buildCertManager(opts, logger, metrics, cl, func() bool { return false })
	if err != nil {
		return err
	}
	if _, err := certMgr.Ensure(ctx); err != nil {
		logger.Error(err, "initial certificate ensure failed; webhook server will retry and stay fail-closed")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	caPublisher := certs.NewWebhookCAPublisher(cl, certs.DefaultWebhookConfigurationName)
	caPublisher.Clock = ports.RealClock{}
	tlsSrv := &serve.TLSHandlerServer{
		Addr:    opts.WebhookAddr,
		Handler: sharedMuxWithInstrumentation(handler, otelMutationWebhook),
		Certs:   certMgr,
		Metrics: metrics,
		Log:     logger.WithName("webhook-server"),
		AfterEnsure: func(ctx context.Context, bundle *certs.Bundle) error {
			_, err := caPublisher.Publish(ctx, bundle.CAPEM)
			return err
		},
	}
	internal := &serve.InternalServer{
		Addr:      opts.MetricsAddr,
		Metrics:   promhttp.Handler(),
		Readiness: internalReadiness(certMgr, handler, nil),
		Log:       logger.WithName("internal-server"),
	}
	errCh := make(chan error, 2)
	go func() { errCh <- tlsSrv.Start(runCtx) }()
	go func() { errCh <- internal.Start(runCtx) }()
	select {
	case <-ctx.Done():
		cancel()
		return nil
	case err := <-errCh:
		cancel()
		if err != nil {
			return fmt.Errorf("webhook process failed: %w", err)
		}
		return nil
	}
}

// runAuditCompaction runs one marker-based compaction sweep over the U5
// audit chain and exits (plan Task 12.1, invoked by the daily
// security-policy-audit-compaction CronJob). Anchors older than the retention
// are marked compacted; no anchor is ever deleted or re-anchored (BR5.3).
func runAuditCompaction(ctx context.Context, opts Options, scheme *runtime.Scheme, cfg *rest.Config, logger logr.Logger) error {
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}
	retentionDays := opts.AuditRetentionDays
	if retentionDays <= 0 {
		retentionDays = int(spaudit.DefaultRetentionDays)
	}
	compactor := spaudit.NewKubeChainCompactor(time.Duration(retentionDays)*24*time.Hour, cl)
	result, err := compactor.Compact(ctx)
	if err != nil {
		return fmt.Errorf("audit chain compaction failed: %w", err)
	}
	logger.Info("audit chain compaction completed",
		"scanned", result.Scanned, "marked", result.Marked, "errors", len(result.Errors),
		"retentionDays", retentionDays)
	for _, compactionErr := range result.Errors {
		logger.Error(compactionErr, "anchor compaction marker update failed")
	}
	if len(result.Errors) > 0 {
		return fmt.Errorf("audit chain compaction completed with %d anchor errors", len(result.Errors))
	}
	return nil
}

// namespaceTenantResolver maps namespaces to tenant IDs through
// NamespaceMapping CRs (U2), refreshing the mapping at most every ttl.
type namespaceTenantResolver struct {
	cl      client.Client
	mu      sync.Mutex
	mapping map[string]string
	fetched time.Time
	ttl     time.Duration
	now     func() time.Time
}

func newNamespaceTenantResolver(cl client.Client) *namespaceTenantResolver {
	return &namespaceTenantResolver{
		cl:      cl,
		mapping: map[string]string{},
		ttl:     10 * time.Second,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// Resolve reports the tenant ID owning the namespace; ok=false means the
// namespace has no tenant mapping (cluster-scoped policies still evaluate).
func (r *namespaceTenantResolver) Resolve(namespace string) (string, bool) {
	if r == nil || r.cl == nil || namespace == "" {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fetched.IsZero() || r.now().Sub(r.fetched) >= r.ttl {
		list := &v1alpha1.NamespaceMappingList{}
		if err := r.cl.List(context.Background(), list); err == nil {
			mapping := make(map[string]string, len(list.Items))
			for i := range list.Items {
				m := list.Items[i]
				if m.Spec.Namespace != "" && m.Spec.TenantId != "" {
					mapping[m.Spec.Namespace] = m.Spec.TenantId
				}
			}
			r.mapping = mapping
			r.fetched = r.now()
		}
	}
	tenant, ok := r.mapping[namespace]
	return tenant, ok
}

// runSecurityPolicyWebhook runs the U5 SecurityPolicyEngine admission webhook
// as an independent deployment (--mode=security-policy-webhook): the
// validating/mutating admission endpoint (Contract 4), the Contract 5 SPI
// evaluation endpoint, the Contract 11 status endpoint, the CRD validating
// webhooks and health/metrics. TLS is served from the U5 webhook certificate
// (security-policy-engine-webhook-tls, cert-manager managed).
func runSecurityPolicyWebhook(ctx context.Context, opts Options, scheme *runtime.Scheme, cfg *rest.Config, logger logr.Logger, metrics *observability.Metrics) error {
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}
	registry, err := newSecurityPolicySPIRegistry()
	if err != nil {
		return err
	}
	pipeline, err := newSecurityPolicyPipeline(ctx, logger, cl, registry)
	if err != nil {
		return err
	}
	// Initial policy cache sync + periodic resync (plan Task 4.1).
	if err := spcontroller.SyncPolicyCache(ctx, cl, pipeline.Cache()); err != nil {
		logger.Error(err, "initial security policy cache sync failed")
	}
	go func() {
		_ = spcontroller.RunPolicyCacheResync(ctx, cl, pipeline.Cache(), spcontroller.DefaultPolicyCacheResyncPeriod, logger.WithName("securitypolicy-cache-resync"))
	}()

	// Audit chain: every decision is written as an AuditAnchor; chain heads
	// are recovered from persisted anchors on startup (plan Task 7.2).
	auditWriter := spaudit.NewWriter(spaudit.WriterOptions{
		AnchorSink: spaudit.AnchorWriterFunc(func(ctx context.Context, anchor *v1alpha1.AuditAnchor) error {
			return cl.Create(ctx, anchor)
		}),
		Clock: func() time.Time { return time.Now().UTC() },
	})
	anchorList := &v1alpha1.AuditAnchorList{}
	if err := cl.List(ctx, anchorList); err != nil {
		logger.Error(err, "audit chain recovery list failed; starting with empty chain heads")
	} else {
		auditWriter.RecoverChainsFromAnchors(anchorList.Items)
	}

	// Contract 25 async publishing. The publisher is transport-agnostic: the
	// Strimzi Kafka producer is wired at deploy time (the approved plan names
	// no Kafka client library), so until a DecisionProducer is injected the
	// publisher routes through its retry/DLQ path and never blocks admission.
	asyncPublisher := spstatus.NewAsyncPublisher(spstatus.AsyncPublisherOptions{
		Observer: spmetrics.DefaultMetrics(),
	})
	go asyncPublisher.Start(ctx)

	u5Server := spwebhook.NewServer(spwebhook.ServerOptions{
		Pipeline:       pipeline,
		Cache:          pipeline.Cache(),
		Registry:       registry,
		DecisionSink:   auditWriter,
		Async:          asyncPublisher,
		TenantResolver: newNamespaceTenantResolver(cl).Resolve,
		Clock:          ports.RealClock{},
		ClusterID:      opts.ClusterID,
		Metrics:        spmetrics.DefaultMetrics(),
	})
	u5Server.SetReady(true)

	certMgr, err := buildSecurityPolicyWebhookCertManager(opts, metrics, cl)
	if err != nil {
		return err
	}
	if _, err := certMgr.Ensure(ctx); err != nil {
		logger.Error(err, "initial U5 webhook certificate ensure failed; server will retry and stay fail-closed")
	}
	tlsSrv := &serve.TLSHandlerServer{
		Addr:    opts.WebhookAddr,
		Handler: u5Server.Handler(),
		Certs:   certMgr,
		Metrics: metrics,
		Log:     logger.WithName("security-policy-webhook-server"),
	}
	internal := &serve.InternalServer{
		Addr:    opts.MetricsAddr,
		Metrics: promhttp.Handler(),
		Readiness: func(context.Context) error {
			if !certMgr.Ready() {
				return fmt.Errorf("U5 webhook certificate not ready")
			}
			return nil
		},
		Log: logger.WithName("security-policy-internal-server"),
	}
	errCh := make(chan error, 2)
	go func() { errCh <- tlsSrv.Start(ctx) }()
	go func() { errCh <- internal.Start(ctx) }()
	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("security policy webhook process failed: %w", err)
		}
		return nil
	}
}

// buildSecurityPolicyWebhookCertManager builds the U5 webhook serving
// certificate manager (security-policy-engine-webhook-tls). cert-manager
// issues and renews it in-cluster; no external ACME is required (air-gap
// compatible, plan Task 10.2).
func buildSecurityPolicyWebhookCertManager(opts Options, metrics *observability.Metrics, cl client.Client) (*certs.Manager, error) {
	serviceName := "security-policy-engine-webhook"
	namespace := opts.OperatorNamespace
	if namespace == "" {
		namespace = "monitoring-system"
	}
	extraDNS := []string{
		serviceName + "." + namespace + ".svc",
		serviceName + "." + namespace + ".svc.cluster.local",
	}
	return certs.NewManager(certs.Options{
		Name:               "security-policy-engine-webhook-tls",
		ServiceName:        serviceName,
		Namespace:          namespace,
		DNSNames:           extraDNS,
		Clock:              ports.RealClock{},
		Store:              certs.NewKubeStore(cl, namespace),
		Metrics:            metrics,
		UseCertManager:     opts.UseCertManager,
		CertManagerPresent: certs.DetectCertManager(cl),
		CanRotate:          func() bool { return false },
	})
}

// proxyRuntimeConfig is the mounted TenantQueryProxy ConfigMap
// (monitoring-stack-<stack>-tenant-proxy-config) shape.
type proxyRuntimeConfig struct {
	Mode        string
	Stack       string
	Namespace   string
	CASecret    string
	TokenSecret string
	AttachCA    string
	StackCA     string
	Backends    map[string]string
}

func parseProxyConfig(data []byte) (proxyRuntimeConfig, error) {
	raw := map[string]string{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return proxyRuntimeConfig{}, fmt.Errorf("parse tenant proxy config: %w", err)
	}
	cfg := proxyRuntimeConfig{
		Mode:        raw["mode"],
		Stack:       raw["stack"],
		Namespace:   raw["namespace"],
		CASecret:    raw["caSecret"],
		TokenSecret: raw["tokenSecret"],
		AttachCA:    raw["attachCA"],
		StackCA:     raw["stackCA"],
		Backends:    map[string]string{},
	}
	for k, v := range raw {
		if !strings.HasPrefix(k, "backend.") {
			continue
		}
		backend := strings.TrimPrefix(k, "backend.")
		switch backend {
		case monitoring.ComponentPrometheus, monitoring.ComponentLoki, monitoring.ComponentTempo:
			if strings.TrimSpace(v) != "" {
				cfg.Backends[backend] = strings.TrimSpace(v)
			}
		}
	}
	if strings.TrimSpace(cfg.Stack) == "" || strings.TrimSpace(cfg.Namespace) == "" {
		return proxyRuntimeConfig{}, fmt.Errorf("tenant proxy config requires stack and namespace")
	}
	if cfg.TokenSecret == "" {
		cfg.TokenSecret = monitoring.TenantProxyTokenSecretName(cfg.Stack)
	}
	return cfg, nil
}

// loadProxyTenancyTLSConfig trusts the rendered operator CA bundle for
// tenancy-manager (Contract 22/26) scope calls. An empty flag falls back to
// system roots (documented for environments where tenancy-manager is signed by
// a public CA).
func loadProxyTenancyTLSConfig(opts Options, readFile func(string) ([]byte, error)) (*tls.Config, error) {
	path := strings.TrimSpace(opts.ProxyTenancyCAFile)
	if path == "" {
		return monitoring.TLSConfigWithCA(nil)
	}
	caPEM, err := readFile(path)
	if err != nil {
		return nil, fmt.Errorf("read tenancy CA bundle %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(caPEM))) == 0 {
		return nil, fmt.Errorf("tenancy CA bundle %s is empty", path)
	}
	return monitoring.TLSConfigWithCA(caPEM)
}

// tenancyCAProvider reads the operator serving CA bundle (operator-webhook-tls
// ca.crt) so U3 renders monitoring-stack-<stack>-tenancy-ca for TenantQueryProxy.
func tenancyCAProvider(reader client.Reader, namespace string) func(context.Context) ([]byte, error) {
	return func(ctx context.Context) ([]byte, error) {
		if reader == nil {
			return nil, fmt.Errorf("tenancy CA reader is not configured")
		}
		sec := &corev1.Secret{}
		if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "operator-webhook-tls"}, sec); err != nil {
			return nil, fmt.Errorf("read operator-webhook-tls tenancy CA: %w", err)
		}
		ca := sec.Data["ca.crt"]
		if len(ca) == 0 {
			return nil, fmt.Errorf("operator-webhook-tls Secret has no ca.crt yet")
		}
		return append([]byte(nil), ca...), nil
	}
}

// runTenantQueryProxy runs the operator-core binary in TenantQueryProxy mode
// (--mode=tenant-query-proxy): HTTPS server on pod port 8447 enforcing
// server-side tenant scoping for Grafana datasources (managed and attach).
func runTenantQueryProxy(ctx context.Context, opts Options, scheme *runtime.Scheme, cfg *rest.Config, logger logr.Logger) error {
	data, err := os.ReadFile(opts.ProxyConfigPath)
	if err != nil {
		return fmt.Errorf("read tenant proxy config: %w", err)
	}
	pcfg, err := parseProxyConfig(data)
	if err != nil {
		return err
	}
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create tenant proxy Kubernetes client: %w", err)
	}
	monMetrics := monitoring.DefaultMetrics()
	tokenProvider := monitoring.SecretTokenProvider{
		Secrets:    monitoring.ClientSecretReader{Reader: cl},
		Namespace:  pcfg.Namespace,
		SecretName: pcfg.TokenSecret,
	}
	var caPEM []byte
	if pcfg.Mode == "managed" && pcfg.StackCA != "" {
		if b, rerr := os.ReadFile(pcfg.StackCA); rerr == nil {
			caPEM = b
		}
	} else if pcfg.AttachCA != "" {
		if b, rerr := os.ReadFile(pcfg.AttachCA); rerr == nil {
			caPEM = b
		}
	}
	upstreamTLS, err := monitoring.TLSConfigWithCA(caPEM)
	if err != nil {
		return fmt.Errorf("build tenant proxy upstream TLS config: %w", err)
	}
	scopeTLS, err := loadProxyTenancyTLSConfig(opts, os.ReadFile)
	if err != nil {
		return err
	}
	saToken, _ := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/token")
	scopeClient, err := monitoring.NewHTTPScopeClient(opts.ProxyTenancyURL, strings.TrimSpace(string(saToken)), scopeTLS, 2*time.Second)
	if err != nil {
		return fmt.Errorf("create tenancy scope client: %w", err)
	}
	proxy := monitoring.NewTenantQueryProxy(monitoring.ProxyConfig{
		StackName: pcfg.Stack,
		Namespace: pcfg.Namespace,
		Mode:      pcfg.Mode,
		Backends:  pcfg.Backends,
		Token:     tokenProvider,
		Scope:     scopeClient,
		TLSConfig: upstreamTLS,
		Metrics:   monMetrics,
		Log:       logger.WithName("tenant-query-proxy"),
	})
	tlsCert, err := tls.LoadX509KeyPair(opts.ProxyTLSCert, opts.ProxyTLSKey)
	if err != nil {
		return fmt.Errorf("load tenant proxy serving certificate: %w", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/tenants/", proxy.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{
		Addr:              opts.ProxyListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{tlsCert}},
	}
	ln, err := net.Listen("tcp", opts.ProxyListenAddr)
	if err != nil {
		return fmt.Errorf("listen for tenant proxy on %s: %w", opts.ProxyListenAddr, err)
	}
	tlsLn := tls.NewListener(ln, srv.TLSConfig)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(tlsLn) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return nil
	case serveErr := <-errCh:
		if serveErr == http.ErrServerClosed {
			return nil
		}
		return fmt.Errorf("tenant proxy server failed: %w", serveErr)
	}
}
