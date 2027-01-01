package monitoring

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/go-logr/logr"

	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Sentinel errors for the TenantQueryProxy.
var (
	ErrProxyUnauthorized   = errors.New("tenant proxy token invalid")
	ErrTenantForbidden     = errors.New("tenant scope denied")
	ErrCrossTenantQuery    = errors.New("cross-tenant query rejected")
	ErrQueryEnforcement    = errors.New("query enforcement failed")
	ErrTenantNotFound      = errors.New("tenant not found")
	ErrScopeUnavailable    = errors.New("tenant scope service unavailable")
	ErrUpstreamUnavailable = errors.New("query backend unavailable")
)

const (
	ProxyErrorUnauthorized  = "Unauthorized"
	ProxyErrorForbidden     = "Forbidden"
	ProxyErrorBadRequest    = "BadRequest"
	ProxyErrorQueryRejected = "QueryRejected"
	ProxyErrorUnavailable   = "ServiceUnavailable"
	ProxyErrorMethod        = "MethodNotAllowed"
)

// TenantScopeInfo is the U2 Contract 22/26 tenant scope used by the proxy.
type TenantScopeInfo struct {
	TenantId   string   `json:"tenantId"`
	Namespaces []string `json:"namespaces"`
}

// TenantScopeClient resolves tenant scope through U2 Contract 22/26.
type TenantScopeClient interface {
	TenantScope(ctx context.Context, tenantId string) (*TenantScopeInfo, error)
}

// HTTPScopeClient queries https://tenancy-manager:<port>/api/v1/tenancy/tenants/<id>/scope.
type HTTPScopeClient struct {
	BaseURL     string
	BearerToken string
	Client      *http.Client
}

// NewHTTPScopeClient builds an HTTPS Contract 26 scope client (fail closed).
func NewHTTPScopeClient(baseURL, token string, tlsConfig *tls.Config, timeout time.Duration) (*HTTPScopeClient, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return nil, fmt.Errorf("tenancy scope base URL must be an https:// URL with a host")
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if tlsConfig == nil {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &HTTPScopeClient{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		BearerToken: token,
		Client:      &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: tlsConfig}},
	}, nil
}

// TenantScope implements TenantScopeClient.
func (c *HTTPScopeClient) TenantScope(ctx context.Context, tenantId string) (*TenantScopeInfo, error) {
	if c == nil || c.Client == nil {
		return nil, fmt.Errorf("%w: scope client is not configured", ErrScopeUnavailable)
	}
	if !ValidTenantId(tenantId) {
		return nil, fmt.Errorf("%w: invalid tenantId", ErrTenantNotFound)
	}
	endpoint := c.BaseURL + "/api/v1/tenancy/tenants/" + url.PathEscape(tenantId) + "/scope"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build scope request", ErrScopeUnavailable)
	}
	if c.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.BearerToken)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrScopeUnavailable, observability.Redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: tenant %q", ErrTenantNotFound, tenantId)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: scope lookup denied (HTTP %d)", ErrTenantForbidden, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: scope lookup HTTP %d", ErrScopeUnavailable, resp.StatusCode)
	}
	var info TenantScopeInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return nil, fmt.Errorf("%w: decode tenant scope", ErrScopeUnavailable)
	}
	if info.TenantId != "" && info.TenantId != tenantId {
		return nil, fmt.Errorf("%w: tenant scope mismatch", ErrTenantForbidden)
	}
	info.TenantId = tenantId
	return &info, nil
}

// TokenProvider supplies the expected per-stack bearer token.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// StaticTokenProvider returns a fixed token (tests).
type StaticTokenProvider struct{ TokenValue string }

// Token implements TokenProvider.
func (p StaticTokenProvider) Token(context.Context) (string, error) {
	if p.TokenValue == "" {
		return "", fmt.Errorf("%w: token is empty", ErrProxyUnauthorized)
	}
	return p.TokenValue, nil
}

// SecretTokenProvider reads the per-stack token Secret via the Kubernetes API.
type SecretTokenProvider struct {
	Secrets    SecretReader
	Namespace  string
	SecretName string
}

// Token implements TokenProvider without logging the value.
func (p SecretTokenProvider) Token(ctx context.Context) (string, error) {
	if p.Secrets == nil {
		return "", fmt.Errorf("%w: token secret reader is not configured", ErrProxyUnauthorized)
	}
	sec, err := p.Secrets.GetSecret(ctx, p.Namespace, p.SecretName)
	if err != nil || sec == nil {
		return "", fmt.Errorf("%w: token secret unavailable", ErrProxyUnauthorized)
	}
	val := strings.TrimSpace(string(sec.Data[TenantProxyTokenKey]))
	if val == "" {
		return "", fmt.Errorf("%w: token secret missing token key", ErrProxyUnauthorized)
	}
	return val, nil
}

// ProxyConfig configures the TenantQueryProxy handler.
type ProxyConfig struct {
	StackName    string
	Namespace    string
	Mode         string
	Backends     map[string]string // prometheus|loki|tempo -> upstream https base URL
	Token        TokenProvider
	Scope        TenantScopeClient
	TLSConfig    *tls.Config
	Client       *http.Client
	Metrics      *Metrics
	Clock        ports.Clock
	Log          logr.Logger
	MaxBodyBytes int64
}

// TenantQueryProxy enforces server-side tenant isolation for Grafana
// datasources (SD-4): bearer token, tenant path validation, U2 Contract 22/26
// scope resolution, tenantId="<tenantId>" label matcher injection/rejection and
// TLS forwarding to the managed/attached backend.
type TenantQueryProxy struct {
	Config ProxyConfig
}

// NewTenantQueryProxy builds the proxy handler.
func NewTenantQueryProxy(cfg ProxyConfig) *TenantQueryProxy {
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	return &TenantQueryProxy{Config: cfg}
}

// Handler implements http.Handler.
func (p *TenantQueryProxy) Handler() http.Handler { return p }

type proxyError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestId string `json:"requestId"`
}

var (
	tenantMatcherRE    = regexp.MustCompile(`tenantId\s*(=~|!~|!=|=)\s*"([^"]*)"`)
	tenantUnquotedRE   = regexp.MustCompile(`tenantId\s*(=~|!~|!=|=)\s*([A-Za-z0-9._-]+)`)
	traceTenantRE      = regexp.MustCompile(`\.tenantId\s*=\s*"([^"]*)"`)
	traceTenantOtherRE = regexp.MustCompile(`tenantId\s*=\s*"([^"]*)"`)
)

func (p *TenantQueryProxy) writeError(w http.ResponseWriter, r *http.Request, status int, code, message, reason string) {
	requestID := observability.RequestIDFromContext(r.Context())
	if requestID == "" {
		requestID = observability.NewID("req")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(proxyError{Code: code, Message: observability.Redact(message), RequestId: requestID})
	if p.Config.Metrics != nil && reason != "" {
		p.Config.Metrics.IncTenantProxyDenied(reason)
	}
}

// ServeHTTP implements http.Handler.
func (p *TenantQueryProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	result := "success"
	defer func() {
		if p.Config.Metrics != nil {
			p.Config.Metrics.IncTenantProxyRequest(result)
		}
	}()
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		p.writeError(w, r, http.StatusMethodNotAllowed, ProxyErrorMethod, "tenant query proxy accepts GET and POST only", "method")
		result = "denied"
		return
	}
	// 1. Bearer token validation against the per-stack Secret token.
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(header), "bearer ") {
		p.writeError(w, r, http.StatusUnauthorized, ProxyErrorUnauthorized, "missing bearer token", "token")
		result = "denied"
		return
	}
	presented := strings.TrimSpace(header[len("Bearer "):])
	expected := ""
	if p.Config.Token != nil {
		if tok, err := p.Config.Token.Token(r.Context()); err == nil {
			expected = tok
		}
	}
	if expected == "" || len(presented) == 0 || subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) != 1 {
		p.writeError(w, r, http.StatusUnauthorized, ProxyErrorUnauthorized, "bearer token rejected", "token")
		result = "denied"
		return
	}
	// 2. Strict path parsing: /tenants/<tenantId>/<backend>/<rest>.
	rawPath := r.URL.EscapedPath()
	lowerPath := strings.ToLower(rawPath)
	if strings.Contains(rawPath, "..") || strings.Contains(lowerPath, "%2f") || strings.Contains(lowerPath, "%5c") || strings.Contains(rawPath, "//") {
		p.writeError(w, r, http.StatusBadRequest, ProxyErrorQueryRejected, "forged tenant path rejected", "forged_path")
		result = "denied"
		return
	}
	segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(segs) < 3 || segs[0] != "tenants" {
		p.writeError(w, r, http.StatusBadRequest, ProxyErrorBadRequest, "path must be /tenants/<tenantId>/<backend>/...", "path")
		result = "denied"
		return
	}
	tenantId := segs[1]
	backend := segs[2]
	if !ValidTenantId(tenantId) {
		p.writeError(w, r, http.StatusBadRequest, ProxyErrorQueryRejected, "tenantId path segment is invalid", "forged_path")
		result = "denied"
		return
	}
	switch backend {
	case ComponentPrometheus, ComponentLoki, ComponentTempo:
	default:
		p.writeError(w, r, http.StatusBadRequest, ProxyErrorQueryRejected, "unknown backend in tenant path", "forged_path")
		result = "denied"
		return
	}
	base := strings.TrimSpace(p.Config.Backends[backend])
	if base == "" {
		p.writeError(w, r, http.StatusServiceUnavailable, ProxyErrorUnavailable, "query backend is not configured for this stack", "backend")
		result = "error"
		return
	}
	if p.Config.Scope == nil {
		p.writeError(w, r, http.StatusServiceUnavailable, ProxyErrorUnavailable, "tenant scope service is not configured; denied fail closed", "scope")
		result = "error"
		return
	}
	// 3. Resolve tenant scope via U2 Contract 22/26 (fail closed).
	scope, err := p.Config.Scope.TenantScope(r.Context(), tenantId)
	if err != nil {
		status := http.StatusServiceUnavailable
		code := ProxyErrorUnavailable
		reason := "scope"
		if errors.Is(err, ErrTenantNotFound) || errors.Is(err, ErrTenantForbidden) {
			status = http.StatusForbidden
			code = ProxyErrorForbidden
			reason = "unknown_tenant"
		}
		p.writeError(w, r, status, code, "tenant scope denied or unavailable: "+err.Error(), reason)
		result = "denied"
		return
	}
	if scope == nil || (scope.TenantId != "" && scope.TenantId != tenantId) {
		p.writeError(w, r, http.StatusForbidden, ProxyErrorForbidden, "tenant scope does not match request path", "cross_tenant")
		result = "denied"
		return
	}
	// 4. Extract and enforce the query.
	_, isForm, formBody, key, query, qerr := extractProxyQuery(r, p.Config.MaxBodyBytes)
	if qerr != nil {
		p.writeError(w, r, http.StatusBadRequest, ProxyErrorQueryRejected, qerr.Error(), "query_parse")
		result = "denied"
		return
	}
	rewritten, ierr := enforceTenantQuery(backend, tenantId, query)
	if ierr != nil {
		status := http.StatusBadRequest
		code := ProxyErrorQueryRejected
		reason := "query_enforcement"
		if errors.Is(ierr, ErrCrossTenantQuery) {
			status = http.StatusForbidden
			code = ProxyErrorForbidden
			reason = "cross_tenant"
		}
		p.writeError(w, r, status, code, ierr.Error(), reason)
		result = "denied"
		return
	}
	// 5. Build upstream request preserving the remainder path.
	rest := strings.Join(segs[3:], "/")
	upstream := strings.TrimRight(base, "/")
	if rest != "" {
		upstream += "/" + rest
	}
	upURL, err := url.Parse(upstream)
	if err != nil {
		p.writeError(w, r, http.StatusBadGateway, ProxyErrorUnavailable, "invalid configured backend URL", "backend")
		result = "error"
		return
	}
	q := upURL.Query()
	if !isForm {
		q.Set(key, rewritten)
		upURL.RawQuery = q.Encode()
	}
	var body io.Reader
	var contentType string
	if isForm {
		form, _ := url.ParseQuery(formBody)
		form.Set(key, rewritten)
		encoded := form.Encode()
		body = strings.NewReader(encoded)
		contentType = "application/x-www-form-urlencoded"
		_ = q
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, upURL.String(), body)
	if err != nil {
		p.writeError(w, r, http.StatusBadGateway, ProxyErrorUnavailable, "could not build upstream request", "backend")
		result = "error"
		return
	}
	// Never forward the proxy bearer token to the query backend.
	if ct := r.Header.Get("Content-Type"); isForm && contentType != "" {
		upReq.Header.Set("Content-Type", contentType)
	} else if ct != "" {
		upReq.Header.Set("Content-Type", ct)
	}
	if accept := r.Header.Get("Accept"); accept != "" {
		upReq.Header.Set("Accept", accept)
	}
	client := p.upstreamClient()
	resp, err := client.Do(upReq)
	if err != nil {
		p.writeError(w, r, http.StatusBadGateway, ProxyErrorUnavailable, "query backend unavailable: "+err.Error(), "upstream")
		result = "error"
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 500 {
		result = "error"
	}
}

func (p *TenantQueryProxy) upstreamClient() *http.Client {
	if p.Config.Client != nil {
		return p.Config.Client
	}
	cfg := p.Config.TLSConfig
	if cfg == nil {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
}

func extractProxyQuery(r *http.Request, maxBody int64) (url.Values, bool, string, string, string, error) {
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		key, val := pickQueryParam(q)
		if key == "" {
			return nil, false, "", "", "", fmt.Errorf("tenant-scoped query parameter is required")
		}
		return q, false, "", key, val, nil
	}
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "application/x-www-form-urlencoded") {
		return nil, false, "", "", "", fmt.Errorf("POST queries must use application/x-www-form-urlencoded")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, false, "", "", "", fmt.Errorf("read query body failed")
	}
	if int64(len(raw)) > maxBody {
		return nil, false, "", "", "", fmt.Errorf("query body too large")
	}
	form, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, false, "", "", "", fmt.Errorf("query body is not valid form encoding")
	}
	key, val := pickQueryParam(form)
	if key == "" {
		return nil, false, "", "", "", fmt.Errorf("tenant-scoped query parameter is required")
	}
	return form, true, string(raw), key, val, nil
}

func pickQueryParam(values url.Values) (string, string) {
	if v := strings.TrimSpace(values.Get("query")); v != "" {
		return "query", v
	}
	if v := strings.TrimSpace(values.Get("q")); v != "" {
		return "q", v
	}
	return "", ""
}

// enforceTenantQuery rejects cross-tenant label references and injects the
// canonical tenantId="<tenantId>" matcher into PromQL/LogQL/TraceQL queries.
func enforceTenantQuery(backend, tenantId, query string) (string, error) {
	if !ValidTenantId(tenantId) {
		return "", fmt.Errorf("invalid tenantId")
	}
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("%w: empty query", ErrQueryEnforcement)
	}
	if backend == ComponentTempo {
		if vals := traceTenantRE.FindAllStringSubmatch(query, -1); len(vals) > 0 {
			for _, m := range vals {
				if m[1] != tenantId {
					return "", fmt.Errorf("%w: query references another tenant", ErrCrossTenantQuery)
				}
			}
			return query, nil
		}
		if vals := traceTenantOtherRE.FindAllStringSubmatch(query, -1); len(vals) > 0 {
			for _, m := range vals {
				if m[1] != tenantId {
					return "", fmt.Errorf("%w: query references another tenant", ErrCrossTenantQuery)
				}
			}
		}
		return injectTraceQLTenant(query, tenantId)
	}
	// PromQL and LogQL label matchers use tenantId="<value>".
	for _, m := range tenantMatcherRE.FindAllStringSubmatch(query, -1) {
		if m[1] != "=" || m[2] != tenantId {
			return "", fmt.Errorf("%w: query references another tenant or non-equality matcher", ErrCrossTenantQuery)
		}
	}
	for _, m := range tenantUnquotedRE.FindAllStringSubmatch(query, -1) {
		if m[1] != "=" || m[2] != tenantId {
			return "", fmt.Errorf("%w: query references another tenant", ErrCrossTenantQuery)
		}
	}
	canonical := TenantMatcher(tenantId)
	if strings.Contains(query, canonical) {
		return query, nil
	}
	if backend == ComponentLoki {
		return injectBracesMatcher(query, canonical)
	}
	return injectPromQLTenant(query, canonical)
}

func injectBracesMatcher(query, matcher string) (string, error) {
	if !strings.Contains(query, "{") || !strings.Contains(query, "}") {
		return "", fmt.Errorf("%w: query must contain a label selector", ErrQueryEnforcement)
	}
	var out strings.Builder
	injections := 0
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch != '{' {
			out.WriteByte(ch)
			continue
		}
		end := strings.IndexByte(query[i:], '}')
		if end < 0 {
			return "", fmt.Errorf("%w: unbalanced label selector", ErrQueryEnforcement)
		}
		end += i
		inner := strings.TrimSpace(query[i+1 : end])
		out.WriteByte('{')
		if inner == "" {
			out.WriteString(matcher)
		} else {
			out.WriteString(inner)
			out.WriteString(",")
			out.WriteString(matcher)
		}
		out.WriteByte('}')
		injections++
		i = end
	}
	if injections == 0 {
		return "", fmt.Errorf("%w: query must contain a label selector", ErrQueryEnforcement)
	}
	return out.String(), nil
}

var promQLKeywords = map[string]bool{
	"by": true, "without": true, "on": true, "ignoring": true, "group_left": true,
	"group_right": true, "bool": true, "offset": true, "and": true, "or": true,
	"unless": true, "atan2": true, "sum": true, "avg": true, "min": true, "max": true,
	"count": true, "stddev": true, "stdvar": true, "topk": true, "bottomk": true,
	"count_values": true, "quantile": true, "group": true, "inf": true, "nan": true,
	"start": true, "end": true, "limitk": true, "limit_ratio": true,
}

func isIdentStart(r byte) bool {
	return r == '_' || r == ':' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isIdentPart(r byte) bool {
	return isIdentStart(r) || (r >= '0' && r <= '9')
}

// groupingClauseRanges returns the byte ranges of grouping/vector-matching
// label-list parentheses (by/without/on/ignoring/group_left/group_right) so
// identifiers inside them are never treated as metric selectors.
func groupingClauseRanges(query string) [][2]int {
	keywords := map[string]bool{
		"by": true, "without": true, "on": true, "ignoring": true,
		"group_left": true, "group_right": true,
	}
	var ranges [][2]int
	i := 0
	for i < len(query) {
		ch := query[i]
		if ch == '"' || ch == '\'' || ch == '`' {
			quote := ch
			i++
			for i < len(query) {
				if query[i] == '\\' && quote != '`' && i+1 < len(query) {
					i += 2
					continue
				}
				if query[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if isIdentStart(ch) {
			j := i + 1
			for j < len(query) && isIdentPart(query[j]) {
				j++
			}
			ident := strings.ToLower(query[i:j])
			if keywords[ident] {
				k := j
				for k < len(query) && (query[k] == ' ' || query[k] == '\t' || query[k] == '\n') {
					k++
				}
				if k < len(query) && query[k] == '(' {
					depth := 0
					m := k
					for ; m < len(query); m++ {
						if query[m] == '(' {
							depth++
						} else if query[m] == ')' {
							depth--
							if depth == 0 {
								ranges = append(ranges, [2]int{k, m})
								m++
								break
							}
						}
					}
					j = m
				}
			}
			i = j
			continue
		}
		i++
	}
	return ranges
}

func indexInRanges(i int, ranges [][2]int) bool {
	for _, r := range ranges {
		if i >= r[0] && i <= r[1] {
			return true
		}
	}
	return false
}

func injectPromQLTenant(query, matcher string) (string, error) {
	var out strings.Builder
	injected := 0
	grouping := groupingClauseRanges(query)
	i := 0
	for i < len(query) {
		ch := query[i]
		if ch == '"' || ch == '\'' || ch == '`' {
			quote := ch
			out.WriteByte(ch)
			i++
			for i < len(query) {
				out.WriteByte(query[i])
				if query[i] == '\\' && quote != '`' && i+1 < len(query) {
					i++
					out.WriteByte(query[i])
				} else if query[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if ch == '{' {
			end := strings.IndexByte(query[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("%w: unbalanced label selector", ErrQueryEnforcement)
			}
			end += i
			inner := strings.TrimSpace(query[i+1 : end])
			out.WriteByte('{')
			if inner == "" {
				out.WriteString(matcher)
			} else {
				out.WriteString(inner)
				out.WriteString(",")
				out.WriteString(matcher)
			}
			out.WriteByte('}')
			injected++
			i = end + 1
			continue
		}
		if isIdentStart(ch) {
			j := i + 1
			for j < len(query) && isIdentPart(query[j]) {
				j++
			}
			ident := query[i:j]
			// Labels inside grouping/vector-matching clauses are not metric
			// selectors and must never receive tenant matchers.
			if indexInRanges(i, grouping) {
				out.WriteString(ident)
				i = j
				continue
			}
			// Duration/unit suffixes like 5m or sub-identifiers are not metric
			// selectors.
			if i > 0 && (isIdentPart(query[i-1]) || query[i-1] == '.' || (query[i-1] >= '0' && query[i-1] <= '9')) {
				out.WriteString(ident)
				i = j
				continue
			}
			// Look ahead to next non-space token.
			k := j
			for k < len(query) && (query[k] == ' ' || query[k] == '\t') {
				k++
			}
			next := byte(0)
			if k < len(query) {
				next = query[k]
			}
			prev := byte(0)
			for p := i - 1; p >= 0; p-- {
				if query[p] != ' ' && query[p] != '\t' {
					prev = query[p]
					break
				}
			}
			// Identifier is a function/aggregator call when followed by '('.
			if next == '(' {
				out.WriteString(ident)
				i = j
				continue
			}
			if next == '{' {
				out.WriteString(ident)
				i = j
				continue
			}
			// Skip matcher operator keywords and label names after by/without/on/ignoring.
			lower := strings.ToLower(ident)
			if promQLKeywords[lower] {
				out.WriteString(ident)
				i = j
				continue
			}
			if prev == '.' || (i > 0 && (query[i-1] == '"' || query[i-1] == '\'')) {
				out.WriteString(ident)
				i = j
				continue
			}
			// Metric selector without braces: append matcher before a range
			// selector '[' or after the identifier.
			out.WriteString(ident)
			out.WriteByte('{')
			out.WriteString(matcher)
			out.WriteByte('}')
			injected++
			_ = prev
			i = j
			continue
		}
		if ch == '.' && i+1 < len(query) && unicode.IsDigit(rune(query[i+1])) {
			out.WriteByte(ch)
			i++
			continue
		}
		out.WriteByte(ch)
		i++
	}
	if injected == 0 {
		return "", fmt.Errorf("%w: query has no metric selector to scope", ErrQueryEnforcement)
	}
	return out.String(), nil
}

func injectTraceQLTenant(query, tenantId string) (string, error) {
	start := strings.IndexByte(query, '{')
	if start < 0 {
		return "", fmt.Errorf("%w: TraceQL query must contain a span selector", ErrQueryEnforcement)
	}
	endRel := strings.IndexByte(query[start:], '}')
	if endRel < 0 {
		return "", fmt.Errorf("%w: unbalanced TraceQL span selector", ErrQueryEnforcement)
	}
	end := start + endRel
	inner := strings.TrimSpace(query[start+1 : end])
	clause := fmt.Sprintf(`.tenantId = "%s"`, tenantId)
	newInner := clause
	if inner != "" {
		newInner = inner + " && " + clause
	}
	return query[:start+1] + newInner + query[end:], nil
}
