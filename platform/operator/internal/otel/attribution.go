package otel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"monitoring.platform.io/operator-core/internal/ports"
)

// QuarantineTenant is the documented internal quarantine scope. It is never
// readable by tenants (BR3.3).
const QuarantineTenant = "_quarantine"

// Attribution sentinel values (BR3.1).
const (
	SentinelUnknown = "unknown"
	SentinelNodeFmt = "node/%s"
)

// TelemetryRecord is the normalized record shape enriched by the attributor
// for metrics/logs/traces/profiles (including Contract 20 profile records).
type TelemetryRecord struct {
	Signal      string
	ClusterID   string
	Namespace   string
	TenantID    string
	Workload    string
	Pod         string
	Node        string
	TraceID     string
	SpanID      string
	Language    string
	Attributes  map[string]string
	ProfileData []byte
}

// NamespaceOwnership is the U2 Contract 22 ownership response.
type NamespaceOwnership struct {
	Namespace string `json:"namespace"`
	TenantID  string `json:"tenantId"`
	Mapped    bool   `json:"mapped"`
}

// TenantScope is the U2 Contract 26 tenant scope response.
type TenantScope struct {
	TenantID   string   `json:"tenantId"`
	Namespaces []string `json:"namespaces"`
	Active     bool     `json:"active"`
}

// ScopeClient reads tenant/namespace scope from U2 TenancyManager.
type ScopeClient interface {
	NamespaceOwnership(ctx context.Context, namespace string) (NamespaceOwnership, error)
	TenantScope(ctx context.Context, tenantID string) (TenantScope, error)
}

// HTTPTenancyScopeClient calls U2 Contract 22/26 over HTTPS with a bearer
// projected ServiceAccount token and CA bundle. Failures are returned to the
// caller which quarantines fail-closed.
type HTTPTenancyScopeClient struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

// NewHTTPScopeClient builds the U2 scope client. caPEM nil uses system roots.
func NewHTTPScopeClient(baseURL, token string, caPEM []byte, timeout time.Duration) (*HTTPTenancyScopeClient, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, fmt.Errorf("tenancy scope base URL is required")
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(caPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("tenancy CA bundle is invalid")
		}
		tlsCfg.RootCAs = pool
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	tr := &http.Transport{TLSClientConfig: tlsCfg, Proxy: nil}
	return &HTTPTenancyScopeClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		Client:  &http.Client{Timeout: timeout, Transport: tr},
	}, nil
}

func (c *HTTPTenancyScopeClient) get(ctx context.Context, path string, out interface{}) error {
	if c == nil || c.Client == nil {
		return fmt.Errorf("tenancy scope client is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return fmt.Errorf("build tenancy scope request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("tenancy scope request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tenancy scope API returned status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode tenancy scope response: %w", err)
	}
	return nil
}

// NamespaceOwnership implements ScopeClient.
func (c *HTTPTenancyScopeClient) NamespaceOwnership(ctx context.Context, namespace string) (NamespaceOwnership, error) {
	var out NamespaceOwnership
	if strings.TrimSpace(namespace) == "" {
		return out, fmt.Errorf("namespace is required")
	}
	if err := c.get(ctx, "/api/v1/tenancy/namespaces/"+url.PathEscape(namespace)+"/ownership", &out); err != nil {
		return out, err
	}
	if out.Namespace == "" {
		out.Namespace = namespace
	}
	return out, nil
}

// TenantScope implements ScopeClient.
func (c *HTTPTenancyScopeClient) TenantScope(ctx context.Context, tenantID string) (TenantScope, error) {
	var out TenantScope
	if strings.TrimSpace(tenantID) == "" {
		return out, fmt.Errorf("tenantID is required")
	}
	if err := c.get(ctx, "/api/v1/tenancy/tenants/"+url.PathEscape(tenantID)+"/scope", &out); err != nil {
		return out, err
	}
	return out, nil
}

// AttributionResult is the outcome of enriching one telemetry record.
type AttributionResult struct {
	TenantID    string
	Quarantined bool
	Conflict    bool
	Method      string
	Attributes  map[string]string
}

// AttributionResolver enriches telemetry with identity attributes and fails
// closed into quarantine for missing/ambiguous/unmapped identity.
type AttributionResolver struct {
	Client         ScopeClient
	ClusterID      string
	EnrichTenantID bool
	Metrics        *Metrics
	Clock          ports.Clock
}

func (r *AttributionResolver) clock() ports.Clock {
	if r == nil || r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

// Resolve enriches rec in place (Attributes map replaced with a copy) and
// returns the attribution outcome.
func (r *AttributionResolver) Resolve(ctx context.Context, rec *TelemetryRecord) (AttributionResult, error) {
	if rec == nil {
		return AttributionResult{Quarantined: true, TenantID: QuarantineTenant, Method: "invalid"}, errors.New("record is required")
	}
	attrs := map[string]string{}
	for k, v := range rec.Attributes {
		attrs[k] = v
	}
	clusterID := rec.ClusterID
	if clusterID == "" && r != nil {
		clusterID = r.ClusterID
	}
	if clusterID == "" {
		clusterID = attrs["clusterId"]
	}
	if clusterID == "" {
		clusterID = SentinelUnknown
	}
	attrs["clusterId"] = clusterID
	rec.ClusterID = clusterID

	namespace := rec.Namespace
	if namespace == "" {
		namespace = attrs["namespace"]
	}
	if namespace == "" {
		namespace = SentinelUnknown
	}
	attrs["namespace"] = namespace
	rec.Namespace = namespace

	// workload and pod keys are always present; host/node telemetry uses
	// explicit sentinels.
	workload := rec.Workload
	if workload == "" {
		workload = attrs["workload"]
	}
	pod := rec.Pod
	if pod == "" {
		pod = attrs["pod"]
	}
	node := rec.Node
	if node == "" {
		node = attrs["node"]
	}
	if pod == "" {
		if node != "" {
			pod = fmt.Sprintf(SentinelNodeFmt, node)
		} else {
			pod = SentinelUnknown
		}
	}
	if workload == "" {
		workload = SentinelUnknown
	}
	attrs["workload"] = workload
	attrs["pod"] = pod
	if node != "" {
		attrs["node"] = node
	}
	rec.Workload = workload
	rec.Pod = pod
	if rec.TraceID != "" {
		attrs["traceId"] = rec.TraceID
	}
	if rec.SpanID != "" {
		attrs["spanId"] = rec.SpanID
	}
	if rec.Language != "" {
		attrs["language"] = rec.Language
	}
	rec.Attributes = attrs

	incomingTenant := strings.TrimSpace(rec.TenantID)
	if incomingTenant == "" {
		incomingTenant = strings.TrimSpace(attrs["tenantId"])
	}
	enrich := true
	if r != nil {
		enrich = r.EnrichTenantID
	}
	method := "namespace-mapping"
	mapped := false
	mappingTenant := ""

	if r != nil && r.Client != nil && namespace != SentinelUnknown {
		ownership, err := r.Client.NamespaceOwnership(ctx, namespace)
		if err != nil {
			// Fail closed: backend error quarantines (never guesses a tenant).
			return r.quarantine(rec, attrs, "mapping-unavailable", incomingTenant)
		}
		if ownership.Mapped && strings.TrimSpace(ownership.TenantID) != "" {
			mapped = true
			mappingTenant = strings.TrimSpace(ownership.TenantID)
		}
	} else if r == nil || r.Client == nil {
		// No mapping source: cannot resolve identity, quarantine fail-closed.
		return r.quarantine(rec, attrs, "mapping-unconfigured", incomingTenant)
	}

	if enrich {
		switch {
		case mapped:
			conflict := incomingTenant != "" && incomingTenant != mappingTenant
			if conflict {
				// Mapping wins; record conflict outcome.
				attrs["tenantId"] = mappingTenant
				rec.TenantID = mappingTenant
				return AttributionResult{
					TenantID: mappingTenant, Conflict: true, Method: "namespace-mapping-conflict", Attributes: attrs,
				}, nil
			}
			attrs["tenantId"] = mappingTenant
			rec.TenantID = mappingTenant
			return AttributionResult{TenantID: mappingTenant, Method: method, Attributes: attrs}, nil
		default:
			// Unmapped namespace: quarantine even if an incoming tenant label
			// exists (mapping is the trusted source).
			return r.quarantine(rec, attrs, "namespace-unmapped", incomingTenant)
		}
	}
	// enrichTenantId=false: never synthesize; require incoming tenantId that
	// matches the namespace mapping.
	if incomingTenant == "" {
		return r.quarantine(rec, attrs, "tenant-missing", incomingTenant)
	}
	if mapped && incomingTenant != mappingTenant {
		return r.quarantine(rec, attrs, "tenant-mismatch", incomingTenant)
	}
	if !mapped {
		// Incoming tenant must at least exist in U2 tenant scope.
		if r.Client == nil {
			return r.quarantine(rec, attrs, "tenant-unverified", incomingTenant)
		}
		scope, err := r.Client.TenantScope(ctx, incomingTenant)
		if err != nil || !scope.Active {
			return r.quarantine(rec, attrs, "tenant-invalid", incomingTenant)
		}
	}
	attrs["tenantId"] = incomingTenant
	rec.TenantID = incomingTenant
	return AttributionResult{TenantID: incomingTenant, Method: "incoming-validated", Attributes: attrs}, nil
}

func (r *AttributionResolver) quarantine(rec *TelemetryRecord, attrs map[string]string, method, incoming string) (AttributionResult, error) {
	attrs["tenantId"] = QuarantineTenant
	attrs["quarantine"] = "true"
	if incoming != "" && incoming != QuarantineTenant {
		// Retain only a boolean conflict marker, never the spoofed value as
		// tenant identity.
		attrs["tenantConflict"] = "true"
	}
	rec.TenantID = QuarantineTenant
	rec.Attributes = attrs
	if r != nil && r.Metrics != nil {
		r.Metrics.IncSeriesDropped("policy", 1)
	}
	return AttributionResult{TenantID: QuarantineTenant, Quarantined: true, Method: method, Attributes: attrs}, nil
}

// ErrUnscopedQuery is returned when a tenant query has no tenant scope.
var ErrUnscopedQuery = errors.New("unscoped tenant query rejected")

// ErrCrossTenantLeak is returned when a query result contains another tenant's
// data.
var ErrCrossTenantLeak = errors.New("cross-tenant data detected")

// FilterTenantRecords enforces tenant isolation on query results: every
// returned record must belong to the requested tenant and never to the
// quarantine scope or another tenant. Unscoped queries are rejected.
func FilterTenantRecords(records []TelemetryRecord, tenantID string) ([]TelemetryRecord, error) {
	t := strings.TrimSpace(tenantID)
	if t == "" || t == QuarantineTenant {
		return nil, ErrUnscopedQuery
	}
	out := make([]TelemetryRecord, 0, len(records))
	for i := range records {
		rec := records[i]
		if rec.TenantID == QuarantineTenant {
			continue
		}
		if rec.TenantID != t {
			return nil, fmt.Errorf("%w: requested %q found %q", ErrCrossTenantLeak, t, rec.TenantID)
		}
		if rec.Attributes != nil {
			if v, ok := rec.Attributes["tenantId"]; ok && v != t {
				return nil, fmt.Errorf("%w: attribute tenantId mismatch", ErrCrossTenantLeak)
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// TenantIsolationSuite exercises a query backend for metrics/logs/traces/
// profiles isolation between two tenants and returns a report; any leak fails.
type TenantIsolationSuite struct {
	Query func(ctx context.Context, tenantID, signal string) ([]TelemetryRecord, error)
}

// TenantIsolationReport is the PASS/FAIL report of the tenant isolation suite.
type TenantIsolationReport struct {
	Signals []string
	Leaks   []string
}

// Passed reports whether no leak was observed.
func (r TenantIsolationReport) Passed() bool { return len(r.Leaks) == 0 }

// RunTenantIsolationSuite queries each signal for tenants A and B and asserts
// no record crosses tenants and unscoped queries are rejected.
func (s TenantIsolationSuite) RunTenantIsolationSuite(ctx context.Context, tenantA, tenantB string) (TenantIsolationReport, error) {
	var report TenantIsolationReport
	if s.Query == nil {
		return report, fmt.Errorf("tenant isolation query function is required")
	}
	for _, signal := range []string{"metrics", "logs", "traces", "profiles"} {
		report.Signals = append(report.Signals, signal)
		for _, pair := range []struct{ owner, other string }{{tenantA, tenantB}, {tenantB, tenantA}} {
			recs, err := s.Query(ctx, pair.owner, signal)
			if err != nil {
				return report, fmt.Errorf("query %s for %s: %w", signal, pair.owner, err)
			}
			filtered, err := FilterTenantRecords(recs, pair.owner)
			if err != nil {
				report.Leaks = append(report.Leaks, fmt.Sprintf("%s/%s: %v", signal, pair.owner, err))
				continue
			}
			if len(filtered) != len(recs) {
				report.Leaks = append(report.Leaks, fmt.Sprintf("%s/%s: quarantine records visible", signal, pair.owner))
			}
			for _, rec := range recs {
				if rec.TenantID != pair.owner {
					report.Leaks = append(report.Leaks, fmt.Sprintf("%s/%s saw tenant %q", signal, pair.owner, rec.TenantID))
				}
			}
		}
	}
	if _, err := s.Query(ctx, "", "metrics"); err == nil {
		// The backend itself may reject; if it does not, Filter rejects below.
		report.Leaks = append(report.Leaks, "unscoped metrics query was accepted by backend")
	}
	return report, nil
}
