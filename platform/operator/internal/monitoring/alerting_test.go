package monitoring

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

const ruleJSONValid = `{"ruleId":"r1","tenantId":"tenant-a","spec":{"groups":[{"name":"availability","rules":[{"alert":"HighErrors","expr":"sum(rate(errors_total[5m])) > 5","labels":{"severity":"critical"},"annotations":{"summary":"errors"}}]}]}}`
const ruleJSONValidTenantB = `{"ruleId":"r2","tenantId":"tenant-b","spec":{"groups":[{"name":"latency","rules":[{"alert":"Slow","expr":"up == 0","labels":{"tenantId":"tenant-b"}}]}]}}`
const amJSONValid = `{"receiverId":"ops","stackId":"stack-a","tenantId":"tenant-a","receiverType":"webhook","receiverURL":"https://alerts.internal/hook","credentialSecretRef":{"name":"alertmanager-webhook","key":"token"},"route":{"matchers":["tenantId=\"tenant-a\""],"receiver":"tenant-tenant-a-ops"}}`
const amJSONInvalid = `{"receiverId":"ops","stackId":"stack-a","tenantId":"tenant-a","receiverType":"webhook","receiverURL":"https://alerts.internal/hook","route":{"matchers":["tenantId=\"tenant-b\""],"receiver":"tenant-tenant-a-ops"}}`

func newAlertingManager(cl client.Client) (*AlertingManager, *reloadRecorder) {
	rec := testRecorder()
	reload := &reloadRecorder{}
	return &AlertingManager{
		Client:       cl,
		Clock:        fixedClock{now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		Metrics:      testMetrics(),
		Recorder:     rec,
		ReloadClient: reload,
	}, reload
}

type reloadRecorder struct {
	reloaded []string
	err      error
}

func (r *reloadRecorder) Reload(_ context.Context, _ *v1alpha1.MonitoringStack, component string) error {
	r.reloaded = append(r.reloaded, component)
	return r.err
}

func TestBuildRulesConfigMapIsolationAndCanonicalLabels(t *testing.T) {
	stack := managedStack("stack-a", "ns-a")
	cm := BuildRulesConfigMap(stack, []AlertingRule{
		{TenantId: "tenant-a", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g1", Rules: []RuleSpec{{Alert: "A", Expr: "up == 0", Labels: map[string]string{"severity": "high"}}}}}}},
		{TenantId: "tenant-a", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g2", Rules: []RuleSpec{{Alert: "B", Expr: "up == 1"}}}}}},
		{TenantId: "tenant-b", Spec: &AlertingRuleSpec{Groups: []RuleGroup{{Name: "g3", Rules: []RuleSpec{{Alert: "C", Expr: "up == 2"}}}}}},
	})
	if cm.Name != "monitoring-stack-stack-a-rules" || cm.Namespace != "ns-a" {
		t.Fatalf("rule ConfigMap name/ns wrong: %s/%s", cm.Namespace, cm.Name)
	}
	if len(cm.Data) != 2 {
		t.Fatalf("expected two tenant keys, got %v", cm.Data)
	}
	tenantA, ok := cm.Data["tenant-a.yaml"]
	if !ok || !strings.Contains(tenantA, "tenantId: tenant-a") || !strings.Contains(tenantA, "managed_by: monitoring-platform-u3") || !strings.Contains(tenantA, "alert: A") || !strings.Contains(tenantA, "alert: B") {
		t.Fatalf("tenant-a rules wrong: %s", tenantA)
	}
	if strings.Contains(tenantA, "tenant-b") || strings.Contains(tenantA, "alert: C") {
		t.Fatalf("tenant-a rules leaked tenant-b: %s", tenantA)
	}
	tenantB := cm.Data["tenant-b.yaml"]
	if !strings.Contains(tenantB, "tenantId: tenant-b") || strings.Contains(tenantB, "alert: A") {
		t.Fatalf("tenant-b rules wrong: %s", tenantB)
	}
	if cm.Labels[LabelManagedBy] != ManagedByValue || cm.Labels[LabelStack] != "stack-a" || len(cm.OwnerReferences) == 0 {
		t.Fatalf("rule ConfigMap ownership labels missing: %+v", cm.Labels)
	}
	if hash := hashConfigMapData(cm.Data); hash == "" || !strings.HasPrefix(hash, "sha256:") {
		t.Fatalf("hash wrong: %q", hash)
	}
}

func TestBuildAlertmanagerConfigMapRouting(t *testing.T) {
	stack := managedStack("stack-a", "ns-a")
	configs := []AlertmanagerConfig{
		{ReceiverId: "hook", StackId: "stack-a", TenantId: "tenant-a", ReceiverType: "webhook", ReceiverURL: "https://alerts.internal/hook", CredentialSecretRef: &SecretRef{Name: "sec", Key: "tok"}, Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-a"`}, Receiver: "tenant-tenant-a-hook"}},
		{ReceiverId: "mail", StackId: "stack-a", TenantId: "tenant-b", ReceiverType: "email", ReceiverURL: "ops@example.com", Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-b-mail"}},
		{ReceiverId: "slack", StackId: "stack-a", TenantId: "tenant-b", ReceiverType: "slack", CredentialSecretRef: &SecretRef{Name: "slack", Key: "url"}, Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-b-slack"}},
		{ReceiverId: "pd", StackId: "stack-a", TenantId: "tenant-b", ReceiverType: "pagerduty", CredentialSecretRef: &SecretRef{Name: "pd", Key: "key"}, Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-b-pd"}},
		{ReceiverId: "og", StackId: "stack-a", TenantId: "tenant-b", ReceiverType: "opsgenie", CredentialSecretRef: &SecretRef{Name: "og"}, Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-b-og"}},
		{ReceiverId: "teams", StackId: "stack-a", TenantId: "tenant-b", ReceiverType: "teams", ReceiverURL: "https://teams.internal/hook", Route: &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-b-teams"}},
	}
	cm, err := BuildAlertmanagerConfigMap(stack, configs)
	if err != nil {
		t.Fatalf("build alertmanager config: %v", err)
	}
	if cm.Name != "monitoring-stack-stack-a-alertmanager-config" {
		t.Fatalf("ConfigMap name = %s", cm.Name)
	}
	doc := cm.Data[AlertmanagerConfigDataKey]
	for _, want := range []string{
		`tenantId="tenant-a"`, `tenantId="tenant-b"`, `tenant-tenant-a-hook`, `tenant-tenant-b-mail`,
		"continue: false", "default-noop", "webhook_configs", "email_configs", "slack_configs",
		"pagerduty_configs", "opsgenie_configs", "msteams_configs",
		"/etc/alertmanager/secrets/sec/tok", "/etc/alertmanager/secrets/slack/url",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("Alertmanager config missing %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, `tenantId="tenant-c"`) {
		t.Fatalf("unexpected tenant in config: %s", doc)
	}
	// Invalid config is rejected by the builder.
	bad := configs[0]
	bad.Route = &AlertmanagerRoute{Matchers: []string{`tenantId="tenant-b"`}, Receiver: "tenant-tenant-a-hook"}
	if _, err := BuildAlertmanagerConfigMap(stack, []AlertmanagerConfig{bad}); err == nil {
		t.Fatal("invalid Alertmanager config must fail")
	}
}

func TestAlertingManagerApplyAndPreserve(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	cl := newFakeClient(stack)
	manager, reload := newAlertingManager(cl)
	rec := manager.Recorder.(*record.FakeRecorder)
	res, err := manager.Apply(ctx, stack, rawExtensions(ruleJSONValid, ruleJSONValidTenantB, amJSONValid))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.ValidationStatus != "Valid" || !res.Applied || !res.Changed || res.AppliedRuleHash == "" || res.AlertmanagerHash == "" {
		t.Fatalf("valid apply result wrong: %+v", res)
	}
	if len(reload.reloaded) != 2 || reload.reloaded[0] != ComponentPrometheus || reload.reloaded[1] != ComponentAlertmanager {
		t.Fatalf("reloads = %v", reload.reloaded)
	}
	events := drainEvents(rec)
	if !hasEvent(events, EventAlertRuleApplied) || !hasEvent(events, EventAlertmanagerConfigOK) {
		t.Fatalf("applied events missing: %v", events)
	}
	rulesCM := &corev1.ConfigMap{}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: RulesConfigMapName("stack-a")}, rulesCM); err != nil {
		t.Fatalf("get rules configmap: %v", err)
	}
	prevRules := rulesCM.Data["tenant-a.yaml"]
	prevHash := res.AppliedRuleHash
	amCM := &corev1.ConfigMap{}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: AlertmanagerConfigMapName("stack-a")}, amCM); err != nil {
		t.Fatalf("get alertmanager configmap: %v", err)
	}
	prevAM := amCM.Data[AlertmanagerConfigDataKey]
	prevAMHash := res.AlertmanagerHash

	// Re-apply identical input is idempotent: no change, no reload.
	reload.reloaded = nil
	res2, err := manager.Apply(ctx, stack, rawExtensions(ruleJSONValid, ruleJSONValidTenantB, amJSONValid))
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if res2.Changed || res2.AppliedRuleHash != prevHash || res2.AlertmanagerHash != prevAMHash || len(reload.reloaded) != 0 {
		t.Fatalf("idempotent apply wrong: %+v reloads=%v", res2, reload.reloaded)
	}
	// Invalid rule update is rejected terminally; previous ConfigMap/hash preserved.
	invalidRule := `{"ruleId":"r1","tenantId":"tenant-a","spec":{"groups":[{"name":"availability","rules":[{"alert":"Broken","expr":"sum(rate(errors_total[5m])"}]}]}}`
	res3, err := manager.Apply(ctx, stack, rawExtensions(invalidRule))
	if err != nil {
		t.Fatalf("invalid apply returned transport error: %v", err)
	}
	if res3.ValidationStatus != "Invalid" || res3.AppliedRuleHash != prevHash || res3.ValidationError == "" {
		t.Fatalf("invalid result wrong: %+v", res3)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: RulesConfigMapName("stack-a")}, rulesCM); err != nil {
		t.Fatalf("re-get rules cm: %v", err)
	}
	if rulesCM.Data["tenant-a.yaml"] != prevRules {
		t.Fatal("previous rule ConfigMap must be preserved on invalid rule")
	}
	events = drainEvents(rec)
	if !hasEvent(events, EventAlertRuleInvalid) {
		t.Fatalf("AlertRuleInvalid event missing: %v", events)
	}
	// Invalid Alertmanager config preserves previous config/hash.
	res4, err := manager.Apply(ctx, stack, rawExtensions(amJSONInvalid))
	if err != nil {
		t.Fatalf("invalid am apply returned error: %v", err)
	}
	if res4.ValidationStatus != "Invalid" || res4.AlertmanagerStatus != "Invalid" || res4.AlertmanagerHash != prevAMHash {
		t.Fatalf("invalid alertmanager result wrong: %+v", res4)
	}
	if err := cl.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: AlertmanagerConfigMapName("stack-a")}, amCM); err != nil {
		t.Fatalf("re-get am cm: %v", err)
	}
	if amCM.Data[AlertmanagerConfigDataKey] != prevAM {
		t.Fatal("previous Alertmanager ConfigMap must be preserved on invalid config")
	}
	events = drainEvents(rec)
	if !hasEvent(events, EventAlertmanagerConfigFail) {
		t.Fatalf("AlertmanagerConfigFailed event missing: %v", events)
	}
	// Empty input is a no-op (keeps existing hashes).
	res5, err := manager.Apply(ctx, stack, nil)
	if err != nil || res5.Applied || res5.AppliedRuleHash != prevHash || res5.AlertmanagerHash != prevAMHash {
		t.Fatalf("empty apply wrong: %+v err=%v", res5, err)
	}
}

func TestAlertingManagerErrorsAndReload(t *testing.T) {
	ctx := context.Background()
	stack := managedStack("stack-a", "ns-a")
	// Nil manager / client.
	if _, err := (*AlertingManager)(nil).Apply(ctx, stack, nil); err == nil {
		t.Fatal("nil manager must fail")
	}
	// Reload error propagates.
	cl := newFakeClient(stack)
	manager, reload := newAlertingManager(cl)
	reload.err = errors.New("reload boom")
	if _, err := manager.Apply(ctx, stack, rawExtensions(ruleJSONValid)); err == nil {
		t.Fatal("reload failure must surface")
	}
	// ConfigMaps lacking the strict two-marker ownership (including unlabeled
	// or other-stack ConfigMaps) are refused untouched.
	for _, tc := range []struct {
		name   string
		labels map[string]string
	}{
		{"foreign managed-by", map[string]string{LabelManagedBy: "someone-else"}},
		{"unlabeled", nil},
		{"missing managed-by", map[string]string{LabelStack: "stack-a"}},
		{"missing stack", map[string]string{LabelManagedBy: ManagedByValue}},
		{"different stack", map[string]string{LabelManagedBy: ManagedByValue, LabelStack: "other-stack"}},
	} {
		t.Run("refuse "+tc.name, func(t *testing.T) {
			existing := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: RulesConfigMapName("stack-a"), Namespace: "ns-a", Labels: tc.labels},
				Data:       map[string]string{"existing.yaml": "groups: []\n"},
			}
			cl2 := newFakeClient(stack, existing)
			m2, _ := newAlertingManager(cl2)
			if _, err := m2.Apply(ctx, stack, rawExtensions(ruleJSONValid)); err == nil {
				t.Fatalf("%s ConfigMap must be refused", tc.name)
			}
			check := &corev1.ConfigMap{}
			if err := cl2.Get(ctx, client.ObjectKey{Namespace: "ns-a", Name: RulesConfigMapName("stack-a")}, check); err != nil {
				t.Fatalf("get existing: %v", err)
			}
			if check.Data["existing.yaml"] != "groups: []\n" {
				t.Fatalf("%s ConfigMap was modified", tc.name)
			}
		})
	}
	// HTTP reload client tests.
	srv, caPEM := newAttachTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/-/reload" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	reloadHTTP := NewHTTPReloadClient(map[string]string{ComponentPrometheus: srv.URL}, caPEM, time.Second)
	if err := reloadHTTP.Reload(ctx, stack, ComponentPrometheus); err != nil {
		t.Fatalf("http reload: %v", err)
	}
	if err := reloadHTTP.Reload(ctx, stack, ComponentAlertmanager); err == nil {
		t.Fatal("missing component endpoint must fail")
	}
	if err := (*HTTPReloadClient)(nil).Reload(ctx, stack, ComponentPrometheus); err == nil {
		t.Fatal("nil reload client must fail")
	}
	srvFail, _ := newAttachTLSServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	reloadFail := NewHTTPReloadClient(map[string]string{ComponentPrometheus: srvFail.URL}, nil, time.Second)
	reloadFail.Client = srvFail.Client()
	if err := reloadFail.Reload(ctx, stack, ComponentPrometheus); err == nil {
		t.Fatal("5xx reload must fail")
	}
	// Invalid base URL path build error.
	badReload := &HTTPReloadClient{ComponentURLs: map[string]string{ComponentPrometheus: "://bad"}, Client: srv.Client()}
	if err := badReload.Reload(ctx, stack, ComponentPrometheus); err == nil {
		t.Fatal("invalid reload URL must fail")
	}
	// ExecutorReloadClient submits reload jobs through the bounded executor.
	exec := NewExecutor(ExecutorOptions{QueueCapacity: 4, Metrics: testMetrics(), Log: testLogger()})
	var reloaded atomic.Int32
	erc := &ExecutorReloadClient{
		Executor: exec,
		Timeout:  time.Second,
		ReloadFunc: func(context.Context, *v1alpha1.MonitoringStack, string) error {
			reloaded.Add(1)
			return nil
		},
	}
	if err := erc.Reload(ctx, stack, ComponentPrometheus); err != nil {
		t.Fatalf("executor reload submit: %v", err)
	}
	exec.mu.Lock()
	queueLen := len(exec.queue)
	var queued ExternalJob
	if queueLen == 1 {
		queued = exec.queue[0]
	}
	exec.mu.Unlock()
	if queueLen != 1 || queued.JobType != JobTypeAlertingReload || !containsString([]string{queued.Key}, stack.Namespace+"/"+stack.Name+"/"+JobTypeAlertingReload+"-"+ComponentPrometheus) {
		t.Fatalf("reload job not queued correctly: len=%d job=%+v", queueLen, queued)
	}
	if err := queued.Fn(ctx); err != nil {
		t.Fatalf("reload job fn: %v", err)
	}
	if reloaded.Load() != 1 {
		t.Fatalf("reload callback calls = %d", reloaded.Load())
	}
	if err := (*ExecutorReloadClient)(nil).Reload(ctx, stack, ComponentPrometheus); err == nil {
		t.Fatal("nil executor reload client must fail")
	}
	// ExecutorReloadClient saturated queue error.
	execFull := NewExecutor(ExecutorOptions{QueueCapacity: 1, Metrics: testMetrics(), Log: testLogger()})
	_ = execFull.Submit(ExternalJob{Key: "fill", Fn: func(context.Context) error { return nil }})
	ercFull := &ExecutorReloadClient{Executor: execFull, ReloadFunc: func(context.Context, *v1alpha1.MonitoringStack, string) error { return nil }}
	if err := ercFull.Reload(ctx, stack, ComponentPrometheus); err == nil {
		t.Fatal("saturated executor reload should error")
	}
}

var _ runtime.RawExtension
