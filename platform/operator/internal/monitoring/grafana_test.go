package monitoring

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

type grafanaStub struct {
	mu          sync.Mutex
	datasources map[string]GrafanaDatasource
	dashboards  map[string]GrafanaDashboard
	folders     map[string]bool
	authHeaders []string
	lastMethod  string
	lastPath    string
	failPath    string
	failStatus  int
}

func newGrafanaStub() *grafanaStub {
	return &grafanaStub{
		datasources: map[string]GrafanaDatasource{},
		dashboards:  map[string]GrafanaDashboard{},
		folders:     map[string]bool{},
	}
}

func (g *grafanaStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.authHeaders = append(g.authHeaders, r.Header.Get("Authorization"))
	g.lastMethod = r.Method
	g.lastPath = r.URL.Path
	if g.failPath != "" && strings.HasPrefix(r.URL.Path, g.failPath) {
		status := g.failStatus
		if status == 0 {
			status = http.StatusInternalServerError
		}
		w.WriteHeader(status)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/datasources":
		var out []map[string]interface{}
		for _, ds := range g.datasources {
			out = append(out, map[string]interface{}{
				"uid": ds.UID, "name": ds.Name, "type": ds.Type, "url": ds.URL, "access": ds.Access, "jsonData": ds.JSONData,
			})
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/datasources/uid/"):
		uid := strings.TrimPrefix(r.URL.Path, "/api/datasources/uid/")
		if uid == "missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var ds GrafanaDatasource
		_ = json.NewDecoder(r.Body).Decode(&ds)
		if ds.UID == "" {
			ds.UID = uid
		}
		ds.Managed = true
		g.datasources[ds.Name] = ds
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/api/datasources":
		var ds GrafanaDatasource
		_ = json.NewDecoder(r.Body).Decode(&ds)
		g.datasources[ds.Name] = ds
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/datasources/uid/"):
		uid := strings.TrimPrefix(r.URL.Path, "/api/datasources/uid/")
		for name, ds := range g.datasources {
			if ds.UID == uid {
				delete(g.datasources, name)
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet && r.URL.Path == "/api/search":
		var out []map[string]interface{}
		for _, d := range g.dashboards {
			var tags []string
			if d.Payload != nil {
				tags = stringSlice(d.Payload["tags"])
			}
			out = append(out, map[string]interface{}{"uid": d.UID, "title": d.Title, "tags": tags})
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/dashboards/uid/"):
		uid := strings.TrimPrefix(r.URL.Path, "/api/dashboards/uid/")
		d, ok := g.dashboards[uid]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"dashboard": d.Payload,
			"meta":      map[string]interface{}{"folderUid": folderUID(d.Folder), "folderTitle": d.Folder},
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/dashboards/db":
		var body struct {
			Dashboard map[string]interface{} `json:"dashboard"`
			FolderUid string                 `json:"folderUid"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		uid, _ := body.Dashboard["uid"].(string)
		title, _ := body.Dashboard["title"].(string)
		g.dashboards[uid] = GrafanaDashboard{
			UID: uid, Title: title, Folder: body.FolderUid, Payload: body.Dashboard,
			Hash: hashJSON(body.Dashboard), Managed: true,
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/dashboards/uid/"):
		uid := strings.TrimPrefix(r.URL.Path, "/api/dashboards/uid/")
		if _, ok := g.dashboards[uid]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(g.dashboards, uid)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/api/folders":
		var body struct {
			UID   string `json:"uid"`
			Title string `json:"title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if g.folders[body.Title] {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		g.folders[body.Title] = true
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/api/folders/fail":
		w.WriteHeader(http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestHTTPGrafanaClientEndToEnd(t *testing.T) {
	stub := newGrafanaStub()
	srv := httptest.NewTLSServer(stub)
	defer srv.Close()
	caPEM := pemEncodeCert(t, srv)
	tlsCfg, err := tlsConfigWithCA(caPEM)
	if err != nil {
		t.Fatalf("tls config: %v", err)
	}
	client, err := GrafanaClientForStack(srv.URL, GrafanaCredentials{AdminUser: "admin", AdminPassword: "pw"}, tlsCfg)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	ctx := context.Background()
	ds := GrafanaDatasource{Name: "tenant-tenant-a-prometheus", Type: "prometheus", URL: "https://proxy/tenants/tenant-a/prometheus", Access: "proxy", SecureJSONData: map[string]string{"httpHeaderValue1": "Bearer tok"}}
	if err := client.UpsertDatasource(ctx, ds); err != nil {
		t.Fatalf("upsert datasource: %v", err)
	}
	listed, err := client.ListDatasources(ctx)
	if err != nil || len(listed) != 1 || listed[0].Name != ds.Name || !listed[0].Managed {
		t.Fatalf("list datasources: %+v err=%v", listed, err)
	}
	if stub.folders["tenant-tenant-a"] {
		t.Fatal("folder should not exist yet")
	}
	if err := client.EnsureFolder(ctx, "tenant-tenant-a"); err != nil {
		t.Fatalf("ensure folder: %v", err)
	}
	if err := client.EnsureFolder(ctx, "tenant-tenant-a"); err != nil {
		t.Fatalf("idempotent folder ensure: %v", err)
	}
	dashboard := GrafanaDashboard{UID: "d1", Title: "Tenant A", Folder: "tenant-tenant-a", Payload: map[string]interface{}{"title": "Tenant A", "tags": []string{"x"}}}
	if err := client.UpsertDashboard(ctx, dashboard); err != nil {
		t.Fatalf("upsert dashboard: %v", err)
	}
	dashList, err := client.ListDashboards(ctx)
	if err != nil || len(dashList) != 1 || !dashList[0].Managed || dashList[0].Hash == "" {
		t.Fatalf("list dashboards: %+v err=%v", dashList, err)
	}
	if err := client.DeleteDashboard(ctx, "d1"); err != nil {
		t.Fatalf("delete dashboard: %v", err)
	}
	if err := client.DeleteDashboard(ctx, "d1"); err != nil {
		t.Fatalf("delete missing dashboard must be idempotent: %v", err)
	}
	if err := client.DeleteDatasource(ctx, effectiveDatasourceUID(ds)); err != nil {
		t.Fatalf("delete datasource: %v", err)
	}
	if err := client.DeleteDatasource(ctx, "absent"); err != nil {
		t.Fatalf("delete missing datasource must be idempotent: %v", err)
	}
	// Basic auth used for admin credentials; secret 404 fallback POST path.
	for _, h := range stub.authHeaders {
		if !strings.HasPrefix(h, "Basic ") {
			t.Fatalf("admin credentials must use Basic auth, got %q", h)
		}
	}
	if _, _, err := client.do(ctx, http.MethodPut, "/api/datasources/uid/missing", GrafanaDatasource{Name: "fallback"}); err == nil {
		t.Fatal("PUT missing should return error before fallback")
	}
	// Direct UpsertDatasource with UID "missing" falls back to POST.
	fallback := GrafanaDatasource{UID: "missing", Name: "fallback-ds", Type: "loki", URL: "https://loki"}
	if err := client.UpsertDatasource(ctx, fallback); err != nil {
		t.Fatalf("upsert fallback: %v", err)
	}
	// Bearer credential path.
	tokenClient, err := GrafanaClientForStack(srv.URL, GrafanaCredentials{BearerToken: "attach-token"}, tlsCfg)
	if err != nil {
		t.Fatalf("token client: %v", err)
	}
	if _, err := tokenClient.ListDatasources(ctx); err != nil {
		t.Fatalf("bearer list: %v", err)
	}
	last := stub.authHeaders[len(stub.authHeaders)-1]
	if last != "Bearer attach-token" {
		t.Fatalf("bearer auth header = %q", last)
	}
	// Default admin user when AdminUser empty.
	noUser, _ := GrafanaClientForStack(srv.URL, GrafanaCredentials{AdminPassword: "pw"}, tlsCfg)
	if _, err := noUser.ListDatasources(ctx); err != nil {
		t.Fatalf("default admin list: %v", err)
	}
	// Error statuses surface as secret-free errors.
	stub.failPath = "/api/datasources"
	stub.failStatus = http.StatusInternalServerError
	if _, err := client.ListDatasources(ctx); err == nil || strings.Contains(err.Error(), "pw") {
		t.Fatalf("expected secret-free error, got %v", err)
	}
	var httpErr *GrafanaHTTPError
	if _, err := client.ListDatasources(ctx); !errors.As(err, &httpErr) || httpErr.StatusCode != 500 {
		t.Fatalf("expected GrafanaHTTPError 500, got %v", err)
	}
	// Network error is wrapped and redacted.
	badURL, _ := GrafanaClientForStack(srv.URL, GrafanaCredentials{AdminPassword: "pw"}, tlsCfg)
	badURL.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial failed for password=pw")
	})}
	if _, err := badURL.ListDatasources(ctx); err == nil || strings.Contains(err.Error(), "password=pw") && !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("network error not redacted: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewHTTPGrafanaClientValidation(t *testing.T) {
	bad := []string{"http://grafana", "https://", "https://user:pass@grafana", "://bad"}
	for _, u := range bad {
		if _, err := NewHTTPGrafanaClient(u, GrafanaCredentials{}, nil); err == nil {
			t.Fatalf("base URL %q must be rejected", u)
		}
	}
	client, err := NewHTTPGrafanaClient("https://grafana.internal:3000/", GrafanaCredentials{}, nil)
	if err != nil {
		t.Fatalf("valid base URL rejected: %v", err)
	}
	if client.BaseURL != "https://grafana.internal:3000" || client.Client == nil {
		t.Fatalf("client wrong: %+v", client)
	}
	// ensureFolder on empty string is a no-op.
	if err := client.EnsureFolder(context.Background(), ""); err != nil {
		t.Fatalf("empty folder should be no-op: %v", err)
	}
}

func pemEncodeCert(t *testing.T, srv *httptest.Server) []byte {
	t.Helper()
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
}

func TestNewGrafanaClientForStack(t *testing.T) {
	ctx := context.Background()
	managed := managedStack("stack-a", "ns-a")
	admin := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: GrafanaAdminSecretName("stack-a"), Namespace: "ns-a"},
		Data:       map[string][]byte{GrafanaAdminUserKey: []byte("admin"), GrafanaAdminPasswordKey: []byte("pw")},
	}
	caSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: StackCASecretName("stack-a"), Namespace: "ns-a"}, Data: map[string][]byte{"ca.crt": []byte("not-a-pem")}}
	client, err := NewGrafanaClientForStack(ctx, managed, newMemSecretReader(admin, caSecret))
	if err == nil {
		t.Fatalf("invalid CA should fail: %+v", client)
	}
	client, err = NewGrafanaClientForStack(ctx, managed, newMemSecretReader(admin))
	if err != nil {
		t.Fatalf("managed client: %v", err)
	}
	httpClient, ok := client.(*HTTPGrafanaClient)
	if !ok || httpClient.BaseURL != "https://monitoring-stack-stack-a-grafana.ns-a.svc.cluster.local:3000" || httpClient.Credentials.AdminPassword != "pw" {
		t.Fatalf("managed client wrong: %+v", httpClient)
	}
	// Missing admin secret/password.
	if _, err := NewGrafanaClientForStack(ctx, managed, newMemSecretReader()); err == nil {
		t.Fatal("missing admin secret must fail")
	}
	noPass := admin.DeepCopy()
	delete(noPass.Data, GrafanaAdminPasswordKey)
	if _, err := NewGrafanaClientForStack(ctx, managed, newMemSecretReader(noPass)); err == nil {
		t.Fatal("missing admin password must fail")
	}
	// Empty user falls back to admin default.
	noUser := admin.DeepCopy()
	delete(noUser.Data, GrafanaAdminUserKey)
	c, err := NewGrafanaClientForStack(ctx, managed, newMemSecretReader(noUser))
	if err != nil {
		t.Fatalf("default user: %v", err)
	}
	if c.(*HTTPGrafanaClient).Credentials.AdminUser != "admin" {
		t.Fatal("default admin user not applied")
	}
	// Attach mode.
	attach := attachStackWithURL("stack-a", "ns-a", "https://grafana.attach.internal")
	if _, err := NewGrafanaClientForStack(ctx, attach, newMemSecretReader()); err == nil {
		t.Fatal("attach missing credentials must fail")
	}
	badCred := attachCredentialSecret("ns-a", nil, map[string]string{"grafana": "tok"})
	badCred.Data["ca.crt"] = []byte("bad-ca")
	if _, err := NewGrafanaClientForStack(ctx, attach, newMemSecretReader(badCred)); err == nil {
		t.Fatal("attach invalid CA must fail")
	}
	creds := attachCredentialSecret("ns-a", nil, map[string]string{"grafana": "attach-token"})
	c, err = NewGrafanaClientForStack(ctx, attach, newMemSecretReader(creds))
	if err != nil {
		t.Fatalf("attach client: %v", err)
	}
	hc := c.(*HTTPGrafanaClient)
	if hc.BaseURL != "https://grafana.attach.internal/grafana" || hc.Credentials.BearerToken != "attach-token" {
		t.Fatalf("attach client wrong: %+v", hc)
	}
	// Attach with no grafana endpoint.
	noGrafana := attach.DeepCopy()
	noGrafana.Spec.Grafana.Enabled = testBool(false)
	noGrafana.Spec.Grafana.Endpoint = ""
	if _, err := NewGrafanaClientForStack(ctx, noGrafana, newMemSecretReader(creds)); err == nil {
		t.Fatal("attach without grafana endpoint must fail")
	}
	// Missing credential key.
	noKey := attachCredentialSecret("ns-a", nil, map[string]string{"loki": "x"})
	if _, err := NewGrafanaClientForStack(ctx, attach, newMemSecretReader(noKey)); err == nil {
		t.Fatal("missing grafana key must fail")
	}
	if _, err := NewGrafanaClientForStack(ctx, nil, nil); err == nil {
		t.Fatal("nil stack/secrets must fail")
	}
}

func TestTenantDatasourcesAndCatalogConversion(t *testing.T) {
	datasources := TenantDatasources("stack-a", "ns-a", map[string][]string{
		"tenant-b":   {"loki", "prometheus", "prometheus", "tempo", "bogus"},
		"tenant-a":   {"prometheus"},
		"bad tenant": {"prometheus"},
	}, "secret-token", []byte("CA-PEM"))
	if len(datasources) != 4 {
		t.Fatalf("expected 4 tenant datasources, got %d: %+v", len(datasources), datasources)
	}
	if datasources[0].Name != "tenant-tenant-a-prometheus" || datasources[1].Name != "tenant-tenant-b-loki" {
		t.Fatalf("tenant datasources not sorted by tenant: %+v", datasources)
	}
	ds := datasources[0]
	wantURL := "https://monitoring-stack-stack-a-tenant-proxy.ns-a.svc.cluster.local/tenants/tenant-a/prometheus"
	if ds.URL != wantURL || ds.Type != "prometheus" || ds.Access != "proxy" {
		t.Fatalf("tenant datasource fields wrong: %+v", ds)
	}
	if ds.SecureJSONData["httpHeaderValue1"] != "Bearer secret-token" {
		t.Fatal("tenant datasource must carry per-stack bearer token")
	}
	if ds.JSONData["tlsAuthWithCACert"] != true || ds.JSONData["tlsCACert"] != "CA-PEM" || ds.JSONData["managedHash"] == "" {
		t.Fatalf("tenant datasource JSONData wrong: %+v", ds.JSONData)
	}
	noCA := TenantDatasources("stack-a", "ns-a", map[string][]string{"tenant-a": {"loki"}}, "t", nil)
	if len(noCA) != 1 || noCA[0].JSONData["tlsAuthWithCACert"] != nil {
		t.Fatalf("no-CA datasource wrong: %+v", noCA)
	}
	// Starter/tenant dashboard conversion.
	dashboards := []Dashboard{
		{DashboardId: "cluster", UID: "cluster", Title: "Cluster", HierarchyLevel: "cluster", Folder: "monitoring-stack", Datasource: "prometheus"},
		{DashboardId: "t1", Title: "Tenant", HierarchyLevel: "tenant", TenantId: "tenant-a", Datasource: "tenant-tenant-a-prometheus", Queries: []DashboardQuery{{Datasource: "tenant-tenant-a-loki", Expr: "{}"}}, Variables: []DashboardVariable{{Name: "namespace", Values: []string{"app"}}}},
	}
	desired := BuildDesiredCatalog(dashboards, datasources)
	if len(desired.Dashboards) != 2 || len(desired.Datasources) != 4 {
		t.Fatalf("desired catalog wrong: %d dashboards %d datasources", len(desired.Dashboards), len(desired.Datasources))
	}
	tenantDash := desired.Dashboards[1]
	if tenantDash.Folder != "tenant-tenant-a" || tenantDash.Hash == "" || !tenantDash.Managed {
		t.Fatalf("tenant dashboard conversion wrong: %+v", tenantDash)
	}
	if tags := stringSlice(tenantDash.Payload["tags"]); len(tags) != 3 || !hasManagedTag(tags) {
		t.Fatalf("dashboard tags wrong: %v", tags)
	}
	// Default folder for dashboard with empty tenant.
	if StarterFolder("") != "monitoring-stack" || StarterFolder("t") != "tenant-t" {
		t.Fatal("StarterFolder wrong")
	}
	if DashboardHash(tenantDash) != tenantDash.Hash {
		t.Fatal("DashboardHash must return precomputed hash")
	}
	if hasManagedTag(nil) || stringSlice(1) != nil {
		t.Fatal("helpers wrong")
	}
}

func TestCatalogReconcilerDriftAndApply(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	client := newFakeGrafanaClient()
	rec := testRecorder()
	rec2 := &CatalogReconciler{Client: client, Metrics: testMetrics(), Recorder: rec}
	desiredDS := TenantDatasources("stack-a", "ns-a", map[string][]string{"tenant-a": {"prometheus", "loki"}}, "tok", nil)
	desiredDash := []GrafanaDashboard{ToGrafanaDashboard(Dashboard{DashboardId: "d1", UID: "d1", Title: "Tenant A", HierarchyLevel: "tenant", TenantId: "tenant-a", Datasource: "tenant-tenant-a-prometheus"})}
	desired := DesiredCatalog{Datasources: desiredDS, Dashboards: desiredDash}

	res, err := rec2.Reconcile(ctx, stack, desired)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if !res.DriftDetected || res.DriftStatus != "InSync" || res.Applied != 3 || client.upserts != 3 {
		t.Fatalf("first reconcile result wrong: %+v upserts=%d", res, client.upserts)
	}
	if len(client.folders) != 1 || !client.folders["tenant-tenant-a"] {
		t.Fatalf("folders not ensured: %+v", client.folders)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventCatalogDrifted) || !hasEvent(events, EventCatalogReconciled) {
		t.Fatalf("drift events missing: %v", events)
	}
	// Second reconcile is no-op and reports InSync.
	client.upserts = 0
	res, err = rec2.Reconcile(ctx, stack, desired)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if res.DriftDetected || res.Applied != 0 || client.upserts != 0 {
		t.Fatalf("second reconcile should be no-op: %+v", res)
	}
	// Manual Grafana edit of a desired dashboard is detected and reconciled.
	edited := client.dashboards["d1"]
	edited.Hash = "manual-edit"
	client.dashboards["d1"] = edited
	res, err = rec2.Reconcile(ctx, stack, desired)
	if err != nil || !res.DriftDetected || res.Applied != 1 {
		t.Fatalf("manual edit not reconciled: res=%+v err=%v", res, err)
	}
	// Manual edit of a datasource URL is detected and reconciled.
	dsName := desiredDS[0].Name
	editedDS := client.datasources[dsName]
	editedDS.URL = "https://evil.internal"
	client.datasources[dsName] = editedDS
	res, err = rec2.Reconcile(ctx, stack, desired)
	if err != nil || !res.DriftDetected || res.Applied != 1 {
		t.Fatalf("datasource drift not reconciled: res=%+v err=%v", res, err)
	}
	// Managed extras are removed; unmanaged extras are left alone.
	client.datasources["stale-managed"] = GrafanaDatasource{UID: "stale-ds", Name: "tenant-old-prometheus", Type: "prometheus", URL: "x", Managed: true}
	client.datasources["user-created"] = GrafanaDatasource{UID: "user-ds", Name: "custom", Type: "prometheus", URL: "x", Managed: false}
	client.dashboards["stale-dash"] = GrafanaDashboard{UID: "stale-dash", Title: "stale", Managed: true}
	client.dashboards["user-dash"] = GrafanaDashboard{UID: "user-dash", Title: "user", Managed: false}
	client.upserts, client.deletes = 0, 0
	res, err = rec2.Reconcile(ctx, stack, desired)
	if err != nil || !res.DriftDetected || res.Deleted != 2 || res.Applied != 0 {
		t.Fatalf("stale cleanup result wrong: %+v err=%v", res, err)
	}
	if _, ok := client.datasources["user-created"]; !ok {
		t.Fatal("unmanaged datasource must be preserved")
	}
	if _, ok := client.dashboards["user-dash"]; !ok {
		t.Fatal("unmanaged dashboard must be preserved")
	}
	if _, ok := client.datasources["stale-managed"]; ok {
		t.Fatal("stale managed datasource must be removed")
	}
	if _, ok := client.dashboards["stale-dash"]; ok {
		t.Fatal("stale managed dashboard must be removed")
	}
}

func TestCatalogReconcilerErrorsAndFactory(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	if _, err := (*CatalogReconciler)(nil).Reconcile(ctx, stack, DesiredCatalog{}); err == nil {
		t.Fatal("nil reconciler must fail")
	}
	if _, err := (&CatalogReconciler{}).Reconcile(ctx, stack, DesiredCatalog{}); err == nil {
		t.Fatal("missing client must fail")
	}
	// ClientFactory path.
	client := newFakeGrafanaClient()
	factory := &CatalogReconciler{
		ClientFactory: func(context.Context, *v1alpha1.MonitoringStack) (GrafanaClient, error) { return client, nil },
		Recorder:      testRecorder(),
	}
	if _, err := factory.Reconcile(ctx, stack, DesiredCatalog{Dashboards: []GrafanaDashboard{{UID: "x", Title: "X", Folder: "monitoring-stack", Payload: map[string]interface{}{"x": 1}}}}); err != nil {
		t.Fatalf("factory reconcile: %v", err)
	}
	failingFactory := &CatalogReconciler{ClientFactory: func(context.Context, *v1alpha1.MonitoringStack) (GrafanaClient, error) {
		return nil, errors.New("factory boom")
	}}
	if res, err := failingFactory.Reconcile(ctx, stack, DesiredCatalog{}); err == nil || res.DriftStatus != "Failed" {
		t.Fatalf("factory error = %+v %v", res, err)
	}
	// List errors.
	errClient := newFakeGrafanaClient()
	errClient.listErr = errors.New("list boom")
	r := &CatalogReconciler{Client: errClient, Metrics: testMetrics()}
	if res, err := r.Reconcile(ctx, stack, DesiredCatalog{}); err == nil || res.DriftStatus != "Failed" {
		t.Fatalf("list error = %+v %v", res, err)
	}
	// Upsert errors (datasource and dashboard).
	upErr := newFakeGrafanaClient()
	upErr.upsertErr = errors.New("upsert boom")
	r = &CatalogReconciler{Client: upErr, Metrics: testMetrics(), Recorder: testRecorder()}
	if res, err := r.Reconcile(ctx, stack, DesiredCatalog{Datasources: []GrafanaDatasource{{Name: "ds", Type: "prometheus", URL: "https://x"}}}); err == nil || res.DriftStatus != "Drifted" {
		t.Fatalf("ds upsert error = %+v %v", res, err)
	}
	upErr2 := newFakeGrafanaClient()
	upErr2.upsertErr = errors.New("upsert boom")
	r = &CatalogReconciler{Client: upErr2, Metrics: testMetrics(), Recorder: testRecorder()}
	if res, err := r.Reconcile(ctx, stack, DesiredCatalog{Dashboards: []GrafanaDashboard{{UID: "d", Title: "D", Folder: "monitoring-stack", Payload: map[string]interface{}{"a": 1}}}}); err == nil || res.DriftStatus != "Drifted" {
		t.Fatalf("dashboard upsert error = %+v %v", res, err)
	}
	// Folder error.
	folderErr := newFakeGrafanaClient()
	folderErr.folderErr = errors.New("folder boom")
	r = &CatalogReconciler{Client: folderErr, Metrics: testMetrics(), Recorder: testRecorder()}
	if _, err := r.Reconcile(ctx, stack, DesiredCatalog{Dashboards: []GrafanaDashboard{{UID: "d", Title: "D", Folder: "tenant-a", Payload: map[string]interface{}{"a": 1}}}}); err == nil {
		t.Fatal("folder error must surface")
	}
	// Delete errors.
	delErr := newFakeGrafanaClient()
	delErr.datasources["old"] = GrafanaDatasource{UID: "old", Name: "tenant-old-loki", Type: "loki", URL: "x", Managed: true}
	delErr.deleteErr = errors.New("delete boom")
	r = &CatalogReconciler{Client: delErr, Metrics: testMetrics()}
	if _, err := r.Reconcile(ctx, stack, DesiredCatalog{}); err == nil {
		t.Fatal("datasource delete error must surface")
	}
	delErr2 := newFakeGrafanaClient()
	delErr2.dashboards["old"] = GrafanaDashboard{UID: "old", Managed: true}
	delErr2.deleteErr = errors.New("delete boom")
	r = &CatalogReconciler{Client: delErr2, Metrics: testMetrics()}
	if _, err := r.Reconcile(ctx, stack, DesiredCatalog{}); err == nil {
		t.Fatal("dashboard delete error must surface")
	}
}
