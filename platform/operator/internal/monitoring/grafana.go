package monitoring

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"k8s.io/client-go/tools/record"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
)

// GrafanaDatasource is a Grafana datasource provisioning document.
type GrafanaDatasource struct {
	UID            string                 `json:"uid,omitempty"`
	Name           string                 `json:"name"`
	Type           string                 `json:"type"`
	URL            string                 `json:"url"`
	Access         string                 `json:"access,omitempty"`
	JSONData       map[string]interface{} `json:"jsonData,omitempty"`
	SecureJSONData map[string]string      `json:"secureJsonData,omitempty"`
	Managed        bool                   `json:"-"`
}

// GrafanaDashboard is a Grafana dashboard provisioning document plus its
// provisioning metadata.
type GrafanaDashboard struct {
	UID     string                 `json:"uid"`
	Title   string                 `json:"title"`
	Folder  string                 `json:"folder,omitempty"`
	Hash    string                 `json:"hash,omitempty"`
	Payload map[string]interface{} `json:"payload,omitempty"`
	Managed bool                   `json:"-"`
}

// GrafanaClient is the Grafana provisioning port (NFR8.4 port/adapter
// boundary; the concrete HTTP client is the only Grafana network code and no
// Grafana/AGPL Go package is imported).
type GrafanaClient interface {
	ListDatasources(ctx context.Context) ([]GrafanaDatasource, error)
	UpsertDatasource(ctx context.Context, ds GrafanaDatasource) error
	DeleteDatasource(ctx context.Context, uid string) error
	ListDashboards(ctx context.Context) ([]GrafanaDashboard, error)
	UpsertDashboard(ctx context.Context, d GrafanaDashboard) error
	DeleteDashboard(ctx context.Context, uid string) error
	EnsureFolder(ctx context.Context, folder string) error
}

// GrafanaCredentials holds Grafana HTTP API credentials. Values come from
// Kubernetes Secrets and are never logged or put into status/errors.
type GrafanaCredentials struct {
	AdminUser     string
	AdminPassword string
	BearerToken   string
}

// HTTPGrafanaClient provisions Grafana over its HTTPS HTTP API.
type HTTPGrafanaClient struct {
	BaseURL     string
	Credentials GrafanaCredentials
	Client      *http.Client
}

// NewHTTPGrafanaClient builds an HTTPS-only Grafana API client.
func NewHTTPGrafanaClient(baseURL string, creds GrafanaCredentials, client *http.Client) (*HTTPGrafanaClient, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return nil, fmt.Errorf("Grafana base URL must be an https:// URL with a host")
	}
	if u.User != nil {
		return nil, fmt.Errorf("Grafana base URL must not embed credentials")
	}
	if client == nil {
		transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
		client = &http.Client{Transport: transport, Timeout: 10 * time.Second}
	}
	return &HTTPGrafanaClient{BaseURL: strings.TrimRight(baseURL, "/"), Credentials: creds, Client: client}, nil
}

func (c *HTTPGrafanaClient) applyAuth(req *http.Request) {
	if c.Credentials.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.Credentials.BearerToken)
		return
	}
	user := c.Credentials.AdminUser
	if user == "" {
		user = DefaultGrafanaAdminUser
	}
	req.SetBasicAuth(user, c.Credentials.AdminPassword)
}

func (c *HTTPGrafanaClient) do(ctx context.Context, method, path string, body interface{}) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, fmt.Errorf("encode Grafana request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, 0, fmt.Errorf("build Grafana request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.applyAuth(req)
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("Grafana API %s %s failed: %s", method, sanitizePath(path), observability.Redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return payload, resp.StatusCode, &GrafanaHTTPError{Method: method, Path: sanitizePath(path), StatusCode: resp.StatusCode}
	}
	return payload, resp.StatusCode, nil
}

// GrafanaHTTPError is a non-2xx Grafana API error (secret-free message).
type GrafanaHTTPError struct {
	Method     string
	Path       string
	StatusCode int
}

// Error implements error.
func (e *GrafanaHTTPError) Error() string {
	return fmt.Sprintf("Grafana API %s %s returned HTTP %d", e.Method, e.Path, e.StatusCode)
}

func sanitizePath(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		return path[:i]
	}
	return path
}

// ListDatasources implements GrafanaClient.
func (c *HTTPGrafanaClient) ListDatasources(ctx context.Context) ([]GrafanaDatasource, error) {
	raw, _, err := c.do(ctx, http.MethodGet, "/api/datasources", nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		UID      string                 `json:"uid"`
		Name     string                 `json:"name"`
		Type     string                 `json:"type"`
		URL      string                 `json:"url"`
		Access   string                 `json:"access"`
		JSONData map[string]interface{} `json:"jsonData"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("decode Grafana datasources: %w", err)
	}
	out := make([]GrafanaDatasource, 0, len(rows))
	for _, r := range rows {
		ds := GrafanaDatasource{UID: r.UID, Name: r.Name, Type: r.Type, URL: r.URL, Access: r.Access, JSONData: r.JSONData}
		ds.Managed = isManagedDatasource(ds)
		out = append(out, ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func isManagedDatasource(ds GrafanaDatasource) bool {
	if strings.HasPrefix(ds.Name, "tenant-") {
		return true
	}
	if ds.JSONData != nil {
		if v, ok := ds.JSONData["managed_by"].(string); ok && v == ManagedRuleValue {
			return true
		}
	}
	return false
}

// UpsertDatasource implements GrafanaClient (idempotent PUT by UID, POST if
// absent).
func (c *HTTPGrafanaClient) UpsertDatasource(ctx context.Context, ds GrafanaDatasource) error {
	if ds.UID == "" {
		ds.UID = datasourceUID(ds.Name)
	}
	if ds.JSONData == nil {
		ds.JSONData = map[string]interface{}{}
	}
	ds.JSONData["managed_by"] = ManagedRuleValue
	_, status, err := c.do(ctx, http.MethodPut, "/api/datasources/uid/"+url.PathEscape(ds.UID), ds)
	if err == nil {
		return nil
	}
	if status == http.StatusNotFound {
		_, _, createErr := c.do(ctx, http.MethodPost, "/api/datasources", ds)
		return createErr
	}
	return err
}

// DeleteDatasource implements GrafanaClient.
func (c *HTTPGrafanaClient) DeleteDatasource(ctx context.Context, uid string) error {
	_, status, err := c.do(ctx, http.MethodDelete, "/api/datasources/uid/"+url.PathEscape(uid), nil)
	if err != nil {
		if status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}

func datasourceUID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "u3-" + hex.EncodeToString(sum[:8])
}

// ListDashboards implements GrafanaClient.
func (c *HTTPGrafanaClient) ListDashboards(ctx context.Context) ([]GrafanaDashboard, error) {
	raw, _, err := c.do(ctx, http.MethodGet, "/api/search?type=dash-db&limit=500", nil)
	if err != nil {
		return nil, err
	}
	var results []struct {
		UID   string   `json:"uid"`
		Title string   `json:"title"`
		Tags  []string `json:"tags"`
	}
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("decode Grafana dashboard search: %w", err)
	}
	out := make([]GrafanaDashboard, 0, len(results))
	for _, r := range results {
		rawDash, status, err := c.do(ctx, http.MethodGet, "/api/dashboards/uid/"+url.PathEscape(r.UID), nil)
		if err != nil {
			if status == http.StatusNotFound {
				continue
			}
			return nil, err
		}
		var doc struct {
			Dashboard map[string]interface{} `json:"dashboard"`
			Meta      struct {
				FolderTitle string `json:"folderTitle"`
				FolderUid   string `json:"folderUid"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(rawDash, &doc); err != nil {
			return nil, fmt.Errorf("decode Grafana dashboard %s: %w", r.UID, err)
		}
		d := GrafanaDashboard{
			UID:     r.UID,
			Title:   r.Title,
			Folder:  doc.Meta.FolderUid,
			Payload: doc.Dashboard,
			Hash:    hashJSON(doc.Dashboard),
		}
		d.Managed = hasManagedTag(r.Tags) || hasManagedTag(stringSlice(doc.Dashboard["tags"]))
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func hasManagedTag(tags []string) bool {
	for _, t := range tags {
		if t == "managed_by="+ManagedRuleValue {
			return true
		}
	}
	return false
}

func stringSlice(v interface{}) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []interface{}:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// UpsertDashboard implements GrafanaClient.
func (c *HTTPGrafanaClient) UpsertDashboard(ctx context.Context, d GrafanaDashboard) error {
	payload := map[string]interface{}{}
	for k, v := range d.Payload {
		payload[k] = v
	}
	payload["uid"] = d.UID
	payload["title"] = d.Title
	tags := stringSlice(payload["tags"])
	tags = filterTag(tags, "managed_by="+ManagedRuleValue)
	tags = filterTag(tags, "managed_by=monitoring-platform-u3")
	tags = append(tags, "managed_by="+ManagedRuleValue)
	payload["tags"] = tags
	body := map[string]interface{}{
		"dashboard": payload,
		"overwrite": true,
	}
	if d.Folder != "" {
		body["folderUid"] = folderUID(d.Folder)
	}
	_, _, err := c.do(ctx, http.MethodPost, "/api/dashboards/db", body)
	return err
}

func filterTag(tags []string, drop string) []string {
	out := tags[:0]
	for _, t := range tags {
		if t != drop {
			out = append(out, t)
		}
	}
	return out
}

// DeleteDashboard implements GrafanaClient.
func (c *HTTPGrafanaClient) DeleteDashboard(ctx context.Context, uid string) error {
	_, status, err := c.do(ctx, http.MethodDelete, "/api/dashboards/uid/"+url.PathEscape(uid), nil)
	if err != nil {
		if status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}

func folderUID(folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return "u3-" + hex.EncodeToString(sum[:8])
}

// EnsureFolder implements GrafanaClient (idempotent create of the folder).
func (c *HTTPGrafanaClient) EnsureFolder(ctx context.Context, folder string) error {
	if folder == "" {
		return nil
	}
	_, status, err := c.do(ctx, http.MethodPost, "/api/folders", map[string]string{
		"uid": folderUID(folder), "title": folder,
	})
	if err != nil && status != http.StatusConflict && status != http.StatusPreconditionFailed {
		return err
	}
	return nil
}

// CatalogResult reports drift detection and applied changes.
type CatalogResult struct {
	DriftStatus   string // InSync, Drifted, Failed
	DriftDetected bool
	Applied       int
	Deleted       int
	DesiredHash   string
}

// CatalogReconciler reconciles the desired Grafana datasource/dashboard
// catalog against live state, reports drift and applies idempotent changes
// (BR3.2).
type CatalogReconciler struct {
	Client        GrafanaClient
	ClientFactory func(ctx context.Context, stack *v1alpha1.MonitoringStack) (GrafanaClient, error)
	Metrics       *Metrics
	Recorder      record.EventRecorder
}

func hashJSON(v interface{}) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// DatasourceHash computes the desired datasource hash (including secure data
// via JSONData managedHash for live comparison).
func DatasourceHash(ds GrafanaDatasource) string {
	return hashJSON(map[string]interface{}{
		"name": ds.Name, "type": ds.Type, "url": ds.URL, "access": ds.Access,
		"jsonData": ds.JSONData, "secureJsonData": ds.SecureJSONData,
	})
}

// datasourceStructuralHash compares the fields Grafana returns in list calls
// (JSONData carries managedHash, which covers secure token changes).
func datasourceStructuralHash(ds GrafanaDatasource) string {
	return hashJSON(map[string]interface{}{
		"name": ds.Name, "type": ds.Type, "url": ds.URL, "access": ds.Access, "jsonData": ds.JSONData,
	})
}

// DashboardHash computes the desired dashboard content hash.
func DashboardHash(d GrafanaDashboard) string {
	if d.Hash != "" {
		return d.Hash
	}
	return hashJSON(d.Payload)
}

// Reconcile reconciles the desired catalog to Grafana. Drift sets Drifted
// while applying and InSync after a successful apply; invalid/remote failures
// preserve previous state and return an error.
func (c *CatalogReconciler) Reconcile(ctx context.Context, stack *v1alpha1.MonitoringStack, desired DesiredCatalog, generation ...int64) (CatalogResult, error) {
	res := CatalogResult{DriftStatus: "InSync"}
	if c == nil {
		return CatalogResult{DriftStatus: "Failed"}, fmt.Errorf("Grafana catalog reconciler is not configured")
	}
	client := c.Client
	if client == nil && c.ClientFactory != nil {
		factoryClient, ferr := c.ClientFactory(ctx, stack)
		if ferr != nil {
			c.recordProvisioning("failure")
			return CatalogResult{DriftStatus: "Failed"}, fmt.Errorf("build Grafana client for stack: %w", ferr)
		}
		client = factoryClient
	}
	if client == nil {
		return CatalogResult{DriftStatus: "Failed"}, fmt.Errorf("Grafana catalog client is not configured")
	}
	liveDS, err := client.ListDatasources(ctx)
	if err != nil {
		c.recordProvisioning("failure")
		if c.Metrics != nil {
			c.Metrics.SetCatalogDrift("datasource", true)
		}
		return CatalogResult{DriftStatus: "Failed"}, fmt.Errorf("list Grafana datasources: %w", err)
	}
	liveDash, err := client.ListDashboards(ctx)
	if err != nil {
		c.recordProvisioning("failure")
		if c.Metrics != nil {
			c.Metrics.SetCatalogDrift("dashboard", true)
		}
		return CatalogResult{DriftStatus: "Failed"}, fmt.Errorf("list Grafana dashboards: %w", err)
	}

	desiredDSByName := map[string]GrafanaDatasource{}
	for _, ds := range desired.Datasources {
		ds.UID = effectiveDatasourceUID(ds)
		desiredDSByName[ds.Name] = ds
	}
	desiredDashByUID := map[string]GrafanaDashboard{}
	for _, d := range desired.Dashboards {
		if d.Hash == "" {
			d.Hash = DashboardHash(d)
		}
		desiredDashByUID[d.UID] = d
	}
	liveDSByName := map[string]GrafanaDatasource{}
	for _, ds := range liveDS {
		liveDSByName[ds.Name] = ds
	}
	liveDashByUID := map[string]GrafanaDashboard{}
	for _, d := range liveDash {
		liveDashByUID[d.UID] = d
	}

	var upsertDS []GrafanaDatasource
	var deleteDS []string
	for name, want := range desiredDSByName {
		live, ok := liveDSByName[name]
		if !ok {
			upsertDS = append(upsertDS, want)
			continue
		}
		liveHash := datasourceStructuralHash(live)
		wantHash := datasourceStructuralHash(want)
		// Compare via the managedHash stored in JSONData too (covers secure
		// token rotation) and structural fields (live list responses never
		// include secureJsonData).
		liveManaged, _ := live.JSONData["managedHash"].(string)
		wantManaged, _ := want.JSONData["managedHash"].(string)
		if liveHash != wantHash || (wantManaged != "" && liveManaged != wantManaged) {
			upsertDS = append(upsertDS, want)
		}
	}
	for name, live := range liveDSByName {
		if _, keep := desiredDSByName[name]; keep {
			continue
		}
		if live.Managed {
			deleteDS = append(deleteDS, live.UID)
		}
	}
	var upsertDash []GrafanaDashboard
	var deleteDash []string
	for uid, want := range desiredDashByUID {
		live, ok := liveDashByUID[uid]
		if !ok {
			upsertDash = append(upsertDash, want)
			continue
		}
		if live.Hash != want.Hash || live.Folder != folderUID(want.Folder) && live.Folder != want.Folder {
			upsertDash = append(upsertDash, want)
		}
	}
	for uid, live := range liveDashByUID {
		if _, keep := desiredDashByUID[uid]; keep {
			continue
		}
		if live.Managed {
			deleteDash = append(deleteDash, uid)
		}
	}
	drifted := len(upsertDS)+len(deleteDS)+len(upsertDash)+len(deleteDash) > 0
	res.DriftDetected = drifted
	res.DesiredHash = hashJSON(map[string]interface{}{"datasources": desired.Datasources, "dashboards": desired.Dashboards})
	if !drifted {
		if c.Metrics != nil {
			c.Metrics.SetCatalogDrift("datasource", false)
			c.Metrics.SetCatalogDrift("dashboard", false)
		}
		c.recordProvisioning("success")
		return res, nil
	}
	res.DriftStatus = "Drifted"
	if c.Metrics != nil {
		if len(upsertDS)+len(deleteDS) > 0 {
			c.Metrics.SetCatalogDrift("datasource", true)
		}
		if len(upsertDash)+len(deleteDash) > 0 {
			c.Metrics.SetCatalogDrift("dashboard", true)
		}
	}
	c.emit(stack, "Warning", EventCatalogDrifted, "Grafana catalog differs from desired catalog; reconciling drift")
	for _, ds := range upsertDS {
		if err := client.UpsertDatasource(ctx, ds); err != nil {
			c.recordProvisioning("failure")
			c.emit(stack, "Warning", EventGrafanaProvisioning, "Grafana datasource provisioning failed: "+observability.Redact(err.Error()))
			return CatalogResult{DriftStatus: "Drifted", DriftDetected: true, Applied: res.Applied}, fmt.Errorf("upsert Grafana datasource %s: %w", ds.Name, err)
		}
		res.Applied++
	}
	for _, uid := range deleteDS {
		if err := client.DeleteDatasource(ctx, uid); err != nil {
			c.recordProvisioning("failure")
			return CatalogResult{DriftStatus: "Drifted", DriftDetected: true, Applied: res.Applied}, fmt.Errorf("delete Grafana datasource %s: %w", uid, err)
		}
		res.Deleted++
	}
	folders := map[string]bool{}
	for _, d := range upsertDash {
		if d.Folder != "" && !folders[d.Folder] {
			if err := client.EnsureFolder(ctx, d.Folder); err != nil {
				c.recordProvisioning("failure")
				return CatalogResult{DriftStatus: "Drifted", DriftDetected: true, Applied: res.Applied}, fmt.Errorf("ensure Grafana folder %s: %w", d.Folder, err)
			}
			folders[d.Folder] = true
		}
		if err := client.UpsertDashboard(ctx, d); err != nil {
			c.recordProvisioning("failure")
			c.emit(stack, "Warning", EventGrafanaProvisioning, "Grafana dashboard provisioning failed: "+observability.Redact(err.Error()))
			return CatalogResult{DriftStatus: "Drifted", DriftDetected: true, Applied: res.Applied}, fmt.Errorf("upsert Grafana dashboard %s: %w", d.UID, err)
		}
		res.Applied++
	}
	for _, uid := range deleteDash {
		if err := client.DeleteDashboard(ctx, uid); err != nil {
			c.recordProvisioning("failure")
			return CatalogResult{DriftStatus: "Drifted", DriftDetected: true, Applied: res.Applied}, fmt.Errorf("delete Grafana dashboard %s: %w", uid, err)
		}
		res.Deleted++
	}
	res.DriftStatus = "InSync"
	if c.Metrics != nil {
		c.Metrics.SetCatalogDrift("datasource", false)
		c.Metrics.SetCatalogDrift("dashboard", false)
	}
	c.recordProvisioning("success")
	c.emit(stack, "Normal", EventCatalogReconciled, fmt.Sprintf("Grafana catalog reconciled: %d applied, %d removed", res.Applied, res.Deleted))
	return res, nil
}

func effectiveDatasourceUID(ds GrafanaDatasource) string {
	if ds.UID != "" {
		return ds.UID
	}
	return datasourceUID(ds.Name)
}

func (c *CatalogReconciler) recordProvisioning(result string) {
	if c.Metrics != nil {
		c.Metrics.IncGrafanaProvisioning(result)
	}
}

func (c *CatalogReconciler) emit(stack *v1alpha1.MonitoringStack, eventType, reason, message string) {
	if c.Recorder == nil || stack == nil {
		return
	}
	c.Recorder.Event(stack, eventType, reason, observability.Redact(message))
}

// DesiredCatalog is the declarative desired Grafana state.
type DesiredCatalog struct {
	Datasources []GrafanaDatasource
	Dashboards  []GrafanaDashboard
}

// TenantDatasources builds per-tenant per-backend Grafana datasources named
// tenant-<tenantId>-<backend> pointing at the TenantQueryProxy path
// /tenants/<tenantId>/<backend> with the per-stack bearer token and per-stack
// CA (SD-4).
func TenantDatasources(stackName, namespace string, tenantBackends map[string][]string, token string, caPEM []byte) []GrafanaDatasource {
	var out []GrafanaDatasource
	tenants := make([]string, 0, len(tenantBackends))
	for t := range tenantBackends {
		tenants = append(tenants, t)
	}
	sort.Strings(tenants)
	proxyHost := fmt.Sprintf("monitoring-stack-%s-tenant-proxy.%s.svc.cluster.local", stackName, namespace)
	for _, tenant := range tenants {
		if !ValidTenantId(tenant) {
			continue
		}
		backends := append([]string(nil), tenantBackends[tenant]...)
		sort.Strings(backends)
		seen := map[string]bool{}
		for _, backend := range backends {
			switch backend {
			case ComponentPrometheus, ComponentLoki, ComponentTempo:
			default:
				continue
			}
			if seen[backend] {
				continue
			}
			seen[backend] = true
			name := fmt.Sprintf("tenant-%s-%s", tenant, backend)
			u := fmt.Sprintf("https://%s/tenants/%s/%s", proxyHost, tenant, backend)
			jsonData := map[string]interface{}{
				"httpHeaderName1": "Authorization",
				"managed_by":      ManagedRuleValue,
			}
			if len(caPEM) > 0 {
				jsonData["tlsAuthWithCACert"] = true
				jsonData["tlsCACert"] = string(caPEM)
			}
			ds := GrafanaDatasource{
				UID:            datasourceUID(name),
				Name:           name,
				Type:           backend,
				URL:            u,
				Access:         "proxy",
				JSONData:       jsonData,
				SecureJSONData: map[string]string{"httpHeaderValue1": "Bearer " + token},
				Managed:        true,
			}
			ds.JSONData["managedHash"] = DatasourceHash(ds)
			out = append(out, ds)
		}
	}
	return out
}

// DefaultDatasources builds the non-tenant Grafana datasources referenced by
// starter dashboards (`prometheus`, `loki`, `tempo`). Managed mode points them
// at the stack backend HTTPS endpoints with the per-stack CA; attach mode
// points them at the attached endpoints with the attach credentials when
// supplied.
func DefaultDatasources(stackName, namespace string, backends map[string]string, caPEM []byte, bearerTokens map[string]string) []GrafanaDatasource {
	_ = stackName
	_ = namespace
	var out []GrafanaDatasource
	for _, backend := range []string{ComponentPrometheus, ComponentLoki, ComponentTempo} {
		url := strings.TrimSpace(backends[backend])
		if url == "" {
			continue
		}
		name := backend
		jsonData := map[string]interface{}{"managed_by": ManagedRuleValue}
		if len(caPEM) > 0 {
			jsonData["tlsAuthWithCACert"] = true
			jsonData["tlsCACert"] = string(caPEM)
		}
		ds := GrafanaDatasource{
			UID:      datasourceUID(name),
			Name:     name,
			Type:     backend,
			URL:      url,
			Access:   "proxy",
			JSONData: jsonData,
			Managed:  true,
		}
		if tok := strings.TrimSpace(bearerTokens[backend]); tok != "" {
			ds.SecureJSONData = map[string]string{"httpHeaderValue1": "Bearer " + tok}
			jsonData["httpHeaderName1"] = "Authorization"
		}
		ds.JSONData["managedHash"] = DatasourceHash(ds)
		out = append(out, ds)
	}
	return out
}

func dashboardDatasourceRefs(payload map[string]interface{}) []string {
	var refs []string
	if s, ok := payload["datasource"].(string); ok && strings.TrimSpace(s) != "" {
		refs = append(refs, s)
	}
	switch panels := payload["panels"].(type) {
	case []map[string]interface{}:
		for _, panel := range panels {
			if s, ok := panel["datasource"].(string); ok && strings.TrimSpace(s) != "" {
				refs = append(refs, s)
			}
		}
	case []interface{}:
		for _, item := range panels {
			if panel, ok := item.(map[string]interface{}); ok {
				if s, ok := panel["datasource"].(string); ok && strings.TrimSpace(s) != "" {
					refs = append(refs, s)
				}
			}
		}
	}
	return refs
}

// MissingDatasourceRefs returns dashboard datasource references that are not
// present in the desired datasource catalog (sorted, unique). Empty means
// every dashboard references a provisioned datasource.
func MissingDatasourceRefs(desired DesiredCatalog) []string {
	have := map[string]bool{}
	for _, ds := range desired.Datasources {
		have[ds.Name] = true
	}
	missing := map[string]bool{}
	for _, d := range desired.Dashboards {
		for _, ref := range dashboardDatasourceRefs(d.Payload) {
			if !have[ref] {
				missing[ref] = true
			}
		}
	}
	out := make([]string, 0, len(missing))
	for ref := range missing {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// BuildDesiredCatalog combines starter/catalog dashboards and tenant
// datasources into the Grafana reconciliation catalog.
func BuildDesiredCatalog(dashboards []Dashboard, datasources []GrafanaDatasource) DesiredCatalog {
	desired := DesiredCatalog{Datasources: datasources}
	for _, d := range dashboards {
		gd := ToGrafanaDashboard(d)
		desired.Dashboards = append(desired.Dashboards, gd)
	}
	return desired
}

// ToGrafanaDashboard converts a catalog Dashboard to a Grafana provisioning
// document (with managed tag and hierarchy metadata).
func ToGrafanaDashboard(d Dashboard) GrafanaDashboard {
	uid := d.UID
	if uid == "" {
		uid = d.DashboardId
	}
	folder := d.Folder
	if folder == "" {
		folder = StarterFolder(d.TenantId)
	}
	tags := []string{"managed_by=" + ManagedRuleValue, "hierarchy=" + d.HierarchyLevel}
	if d.TenantId != "" {
		tags = append(tags, "tenant="+d.TenantId)
	}
	queries := make([]map[string]interface{}, 0, len(d.Queries))
	for _, q := range d.Queries {
		queries = append(queries, map[string]interface{}{"datasource": q.Datasource, "expr": q.Expr})
	}
	templating := make([]interface{}, 0, len(d.Variables))
	for _, v := range d.Variables {
		templating = append(templating, map[string]interface{}{"name": v.Name, "values": v.Values, "query": v.Query})
	}
	payload := map[string]interface{}{
		"uid":        uid,
		"title":      d.Title,
		"tags":       tags,
		"datasource": d.Datasource,
		"panels":     queries,
		"templating": templating,
		"metadata": map[string]interface{}{
			"dashboardId":    d.DashboardId,
			"hierarchyLevel": d.HierarchyLevel,
			"tenantId":       d.TenantId,
			"starter":        d.Starter,
			"folder":         folder,
		},
	}
	return GrafanaDashboard{
		UID:     uid,
		Title:   d.Title,
		Folder:  folder,
		Hash:    hashJSON(payload),
		Payload: payload,
		Managed: true,
	}
}

// GrafanaClientForStack builds the HTTPS Grafana client for a stack from its
// endpoint and credentials. Managed mode reads the generated admin Secret;
// attach mode uses the attached Grafana endpoint and credential.
func GrafanaClientForStack(baseURL string, creds GrafanaCredentials, tlsConfig *tls.Config) (*HTTPGrafanaClient, error) {
	if tlsConfig == nil {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsConfig}}
	return NewHTTPGrafanaClient(baseURL, creds, client)
}

// NewGrafanaClientForStack resolves the stack's Grafana endpoint and
// credentials from Kubernetes Secrets and returns an HTTPS client. Secret
// values are used only in memory and never logged or placed in status.
func NewGrafanaClientForStack(ctx context.Context, stack *v1alpha1.MonitoringStack, secrets SecretReader) (GrafanaClient, error) {
	if stack == nil || secrets == nil {
		return nil, fmt.Errorf("stack and secret reader are required")
	}
	if stack.Spec.Mode == v1alpha1.MonitoringStackModeManaged {
		adminSec, err := secrets.GetSecret(ctx, stack.Namespace, GrafanaAdminSecretName(stack.Name))
		if err != nil {
			return nil, fmt.Errorf("read Grafana admin Secret: %w", err)
		}
		user := string(adminSec.Data[GrafanaAdminUserKey])
		if user == "" {
			user = DefaultGrafanaAdminUser
		}
		password := string(adminSec.Data[GrafanaAdminPasswordKey])
		if password == "" {
			return nil, fmt.Errorf("Grafana admin Secret is missing admin-password")
		}
		var caPEM []byte
		if caSec, cerr := secrets.GetSecret(ctx, stack.Namespace, StackCASecretName(stack.Name)); cerr == nil && caSec != nil {
			caPEM = caSec.Data["ca.crt"]
		}
		tlsCfg, err := tlsConfigWithCA(caPEM)
		if err != nil {
			return nil, err
		}
		base := fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", ComponentServiceName(stack.Name, ComponentGrafana), stack.Namespace, PortGrafana)
		return GrafanaClientForStack(base, GrafanaCredentials{AdminUser: user, AdminPassword: password}, tlsCfg)
	}
	if stack.Spec.Grafana == nil || stack.Spec.Grafana.Endpoint == "" {
		return nil, fmt.Errorf("attach mode Grafana endpoint is not configured")
	}
	credSec, err := secrets.GetSecret(ctx, stack.Namespace, v1alpha1.MonitoringStackCredentialSecretName)
	if err != nil {
		return nil, fmt.Errorf("read attach credential Secret: %w", err)
	}
	key := "grafana"
	if stack.Spec.Grafana.CredentialSecretRef != nil {
		key = stack.Spec.Grafana.CredentialSecretRef.EffectiveKey(ComponentGrafana)
	}
	token := strings.TrimSpace(string(credSec.Data[key]))
	if token == "" {
		return nil, fmt.Errorf("attach credential key %q is missing", key)
	}
	tlsCfg, err := tlsConfigWithCA(credSec.Data["ca.crt"])
	if err != nil {
		return nil, err
	}
	return GrafanaClientForStack(stack.Spec.Grafana.Endpoint, GrafanaCredentials{BearerToken: token}, tlsCfg)
}
