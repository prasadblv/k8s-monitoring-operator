package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/admission"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

type failingReader struct {
	getErr  error
	listErr error
}

func (f failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return f.getErr
}

func (f failingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return f.listErr
}

func admissionReqFor(op string, obj interface{}) ports.EvaluationRequest {
	var name string
	switch o := obj.(type) {
	case *v1alpha1.Tenant:
		name = o.Name
	case *v1alpha1.NamespaceMapping:
		name = o.Name
	case *v1alpha1.EbpfAgentPolicy:
		name = o.Name
	}
	return ports.EvaluationRequest{
		ReviewUid: "uid-1",
		Operation: op,
		Name:      name,
		Object:    bddMap(nil, obj),
	}
}

func TestResourceAdmissionEvaluatorBypassesDecisionCacheOnStateChange(t *testing.T) {
	ctx := context.Background()
	fake := bddClient()
	audit := &testutil.FakeAuditStore{}
	handler := admission.NewHandler(admission.Options{CacheTTL: time.Minute, CacheMaxEntries: 16}, NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, fake), audit)
	tenant := bddTenant("team-b", "shared-ns")
	raw, err := json.Marshal(tenant)
	if err != nil {
		t.Fatalf("marshal tenant: %v", err)
	}
	req := &admissionv1.AdmissionRequest{
		UID:       "cache-bypass-1",
		Operation: admissionv1.Create,
		Kind: metav1.GroupVersionKind{
			Group: v1alpha1.GroupVersion.Group, Version: v1alpha1.GroupVersion.Version, Kind: "Tenant",
		},
		Resource: metav1.GroupVersionResource{
			Group: v1alpha1.GroupVersion.Group, Version: v1alpha1.GroupVersion.Version, Resource: "tenants",
		},
		Name:   "team-b",
		Object: runtime.RawExtension{Raw: raw},
	}
	first := handler.HandleAdmission(ctx, req)
	if first == nil || !first.Allowed {
		t.Fatalf("initial Tenant create with no conflict must be allowed: %+v", first)
	}
	// A new conflicting Tenant appears after the first decision; the same
	// admission request must now be denied even though CacheTTL is 1 minute.
	if err := fake.Create(ctx, bddTenant("team-a", "shared-ns")); err != nil {
		t.Fatalf("create conflicting tenant: %v", err)
	}
	second := handler.HandleAdmission(ctx, req)
	if second == nil || second.Allowed {
		t.Fatalf("Tenant create after conflicting ownership appeared must be denied (no stale cached allow): %+v", second)
	}
	if got := len(audit.Recorded()); got != 2 {
		t.Fatalf("both decisions must write mandatory audit records, got %d", got)
	}
}

func TestResourceAdmissionEvaluatorTenantValidation(t *testing.T) {
	ctx := context.Background()
	valid := bddTenant("team-a", "team-a-ns")
	pods := int32(-1)
	invalid := bddTenant("team-bad", "ns")
	invalid.Spec.Quotas = &v1alpha1.TenantQuotas{Pods: &pods}

	t.Run("valid create allowed with tenancy policy id", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient())
		res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", valid))
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if !res.Allowed || res.PolicyId != PolicyTenancyValidation || res.Reason == "" {
			t.Fatalf("unexpected allow result: %+v", res)
		}
	})
	t.Run("invalid create denied with reason", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(ports.DenyAllEvaluator{}, bddClient())
		res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", invalid))
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if res.Allowed || res.PolicyId != PolicyTenancyValidation || !strings.Contains(res.Reason, "pods") {
			t.Fatalf("unexpected deny result: %+v", res)
		}
	})
	t.Run("namespace conflict with existing tenant denied", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient(bddTenant("team-a", "shared-ns")))
		conflict := bddTenant("team-b", "shared-ns")
		res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", conflict))
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if res.Allowed || !strings.Contains(res.Reason, "already owned") {
			t.Fatalf("conflict must be denied: %+v", res)
		}
	})
	t.Run("namespace conflict with owned mapping of other tenant denied", func(t *testing.T) {
		mapping := &v1alpha1.NamespaceMapping{
			ObjectMeta: metav1.ObjectMeta{Name: "owned-shared"},
			Spec: v1alpha1.NamespaceMappingSpec{
				TenantId: "team-a", Namespace: "shared-ns",
				MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true,
			},
		}
		eval := NewResourceAdmissionEvaluator(nil, bddClient(mapping))
		conflict := bddTenant("team-b", "shared-ns")
		res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", conflict))
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if res.Allowed || !strings.Contains(res.Reason, "already owned") {
			t.Fatalf("owned mapping conflict must be denied: %+v", res)
		}
	})
	t.Run("mapped mapping of other tenant does not block owned tenant", func(t *testing.T) {
		mapping := &v1alpha1.NamespaceMapping{
			ObjectMeta: metav1.ObjectMeta{Name: "mapped-shared"},
			Spec: v1alpha1.NamespaceMappingSpec{
				TenantId: "team-a", Namespace: "shared-ns",
				MappingType: v1alpha1.NamespaceMappingTypeMapped, OwnedByTenant: false,
			},
		}
		eval := NewResourceAdmissionEvaluator(nil, bddClient(mapping))
		owner := bddTenant("team-b", "shared-ns")
		res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", owner))
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("owned membership takes precedence over mapped claim: %+v", res)
		}
	})
	t.Run("update of existing tenant with same namespaces allowed", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient(valid.DeepCopy()))
		updated := valid.DeepCopy()
		updated.Spec.Quotas = &v1alpha1.TenantQuotas{CPU: "2"}
		res, err := eval.Evaluate(ctx, admissionReqFor("UPDATE", updated))
		if err != nil || !res.Allowed {
			t.Fatalf("self update must be allowed: res=%+v err=%v", res, err)
		}
	})
	t.Run("missing name denied", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient())
		noName := &v1alpha1.Tenant{Spec: v1alpha1.TenantSpec{Namespaces: []string{"ns"}}}
		req := admissionReqFor("CREATE", noName)
		req.Object = map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "Tenant", "spec": map[string]interface{}{"namespaces": []string{"ns"}}}
		res, err := eval.Evaluate(ctx, req)
		if err != nil || res.Allowed || !strings.Contains(res.Reason, "metadata.name") {
			t.Fatalf("missing metadata.name must be denied: res=%+v err=%v", res, err)
		}
	})
	t.Run("decode failure denied", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient())
		res, err := eval.Evaluate(ctx, ports.EvaluationRequest{
			Operation: "CREATE",
			Object: map[string]interface{}{
				"apiVersion": "monitoring.platform.io/v1alpha1",
				"kind":       "Tenant",
				"metadata":   map[string]interface{}{"name": "x"},
				"spec":       "not-an-object",
			},
		})
		if err != nil || res.Allowed {
			t.Fatalf("decode failure must be denied: res=%+v err=%v", res, err)
		}
	})
	t.Run("nil object denied", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient())
		res, err := eval.Evaluate(ctx, ports.EvaluationRequest{
			Operation: "CREATE",
			Object:    map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "Tenant"},
			Name:      "x",
		})
		if err != nil || res.Allowed || !strings.Contains(res.Reason, "namespaces") {
			t.Fatalf("empty Tenant spec must be denied: res=%+v err=%v", res, err)
		}
	})
	t.Run("delete allowed (retention default)", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, bddClient())
		res, err := eval.Evaluate(ctx, admissionReqFor("DELETE", valid))
		if err != nil || !res.Allowed {
			t.Fatalf("Tenant delete must be admitted: res=%+v err=%v", res, err)
		}
	})
	t.Run("list error fails closed", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, failingReader{listErr: errors.New("apiserver down")})
		if _, err := eval.Evaluate(ctx, admissionReqFor("CREATE", valid)); err == nil {
			t.Fatal("lookup failure must return error (fail closed)")
		}
	})
	t.Run("no reader fails closed", func(t *testing.T) {
		eval := &ResourceAdmissionEvaluator{Next: ports.DenyAllEvaluator{}}
		if _, err := eval.Evaluate(ctx, admissionReqFor("CREATE", valid)); err == nil {
			t.Fatal("missing reader must fail closed")
		}
	})
}

func TestResourceAdmissionEvaluatorTenantDeletionDecision(t *testing.T) {
	ctx := context.Background()
	record := bddValidDecisionRecord("decision-1")
	decisionByID := bddValidDecisionRecord("record-name")
	decisionByID.Spec.DecisionId = "decision-by-id"
	mutable := bddValidDecisionRecord("mutable")
	mutable.Spec.Immutable = false

	tenantWithRef := func(ref string) *v1alpha1.Tenant {
		tenant := bddTenant("team-del", "team-del-ns")
		tenant.Spec.DeletionRequested = true
		tenant.Spec.DeletionDecisionRef = ref
		return tenant
	}

	cases := []struct {
		name       string
		ref        string
		objects    []client.Object
		reader     client.Reader
		wantAllow  bool
		wantErr    bool
		wantReason string
	}{
		{"valid record by name allows", "decision-1", []client.Object{record}, nil, true, false, ""},
		{"valid record by decisionId allows", "decision-by-id", []client.Object{decisionByID}, nil, true, false, ""},
		{"missing record denies", "missing", nil, nil, false, false, "does not reference an existing"},
		{"empty ref denies", "  ", nil, nil, false, false, "deletionDecisionRef"},
		{"mutable record denies", "mutable", []client.Object{mutable}, nil, false, false, "immutable"},
		{"lookup error fails closed", "decision-1", nil, failingReader{getErr: errors.New("boom"), listErr: errors.New("boom")}, false, true, ""},
		{"list error after get notfound fails closed", "decision-1", nil, failingReader{getErr: apierrors.NewNotFound(schema.GroupResource{Resource: "auditdecisionrecords"}, "decision-1"), listErr: errors.New("boom")}, false, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := tc.reader
			if reader == nil {
				reader = bddClient(tc.objects...)
			}
			eval := NewResourceAdmissionEvaluator(nil, reader)
			res, err := eval.Evaluate(ctx, admissionReqFor("UPDATE", tenantWithRef(tc.ref)))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected fail-closed error, got result %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Allowed != tc.wantAllow {
				t.Fatalf("allowed=%v want %v (reason=%q)", res.Allowed, tc.wantAllow, res.Reason)
			}
			if tc.wantReason != "" && !strings.Contains(res.Reason, tc.wantReason) {
				t.Fatalf("reason %q must contain %q", res.Reason, tc.wantReason)
			}
		})
	}
}

func TestResourceAdmissionEvaluatorNamespaceMapping(t *testing.T) {
	ctx := context.Background()
	tenantA := bddTenant("tenant-a", "ns-a")
	tenantB := bddTenant("tenant-b", "ns-b")
	mappingObj := func(name, tenant, ns string, mtype v1alpha1.NamespaceMappingType, owned bool) *v1alpha1.NamespaceMapping {
		return &v1alpha1.NamespaceMapping{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NamespaceMapping"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: v1alpha1.NamespaceMappingSpec{
				TenantId: tenant, Namespace: ns, MappingType: mtype, OwnedByTenant: owned,
			},
		}
	}
	cases := []struct {
		name       string
		mapping    *v1alpha1.NamespaceMapping
		objects    []client.Object
		reader     client.Reader
		wantAllow  bool
		wantErr    bool
		wantReason string
	}{
		{"valid mapped allow", mappingObj("m1", "tenant-a", "ns-new", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA}, nil, true, false, "not recreated"},
		{"valid owned allow", mappingObj("m1", "tenant-a", "ns-new", v1alpha1.NamespaceMappingTypeOwned, true), []client.Object{tenantA}, nil, true, false, "owned"},
		{"invalid spec deny", mappingObj("m1", "tenant-a", "ns", v1alpha1.NamespaceMappingTypeOwned, false), []client.Object{tenantA}, nil, false, false, "ownedByTenant"},
		{"missing tenant deny", mappingObj("m1", "missing", "ns-new", v1alpha1.NamespaceMappingTypeMapped, false), nil, nil, false, false, "does not exist"},
		{"tenant lookup error fails closed", mappingObj("m1", "tenant-a", "ns-new", v1alpha1.NamespaceMappingTypeMapped, false), nil, failingReader{getErr: errors.New("down")}, false, true, ""},
		{"mapped claim on owned tenant namespace denied", mappingObj("m1", "tenant-b", "ns-a", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA, tenantB}, nil, false, false, "already owned"},
		{"owned claim on owned tenant namespace denied", mappingObj("m1", "tenant-b", "ns-a", v1alpha1.NamespaceMappingTypeOwned, true), []client.Object{tenantA, tenantB}, nil, false, false, "already owned"},
		{"mapped claim on owned mapping denied", mappingObj("m1", "tenant-b", "ns-x", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA, tenantB, mappingObj("owned", "tenant-a", "ns-x", v1alpha1.NamespaceMappingTypeOwned, true)}, nil, false, false, "owned"},
		{"mapped claim conflicts with first mapped claim", mappingObj("m1", "tenant-b", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA, tenantB, mappingObj("first", "tenant-a", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false)}, nil, false, false, "first mapping wins"},
		{"owned claim overrides existing mapped claim", mappingObj("m1", "tenant-b", "ns-y", v1alpha1.NamespaceMappingTypeOwned, true), []client.Object{tenantA, tenantB, mappingObj("first", "tenant-a", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false)}, nil, true, false, "precedence"},
		{"same tenant mapping allowed", mappingObj("m1", "tenant-a", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA, mappingObj("first", "tenant-a", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false)}, nil, true, false, "not recreated"},
		{"delete allowed", mappingObj("m1", "tenant-a", "ns-y", v1alpha1.NamespaceMappingTypeMapped, false), []client.Object{tenantA}, nil, true, false, "untouched"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := tc.reader
			if reader == nil {
				reader = bddClient(tc.objects...)
			}
			eval := NewResourceAdmissionEvaluator(nil, reader)
			op := "CREATE"
			if tc.name == "delete allowed" {
				op = "DELETE"
			}
			res, err := eval.Evaluate(ctx, admissionReqFor(op, tc.mapping))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected fail-closed error, got %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Allowed != tc.wantAllow {
				t.Fatalf("allowed=%v want %v reason=%q", res.Allowed, tc.wantAllow, res.Reason)
			}
			if tc.wantReason != "" && !strings.Contains(res.Reason, tc.wantReason) {
				t.Fatalf("reason %q must contain %q", res.Reason, tc.wantReason)
			}
		})
	}
	t.Run("list error fails closed", func(t *testing.T) {
		eval := NewResourceAdmissionEvaluator(nil, failingReader{getErr: nil, listErr: errors.New("down")})
		// The tenant Get returns zero-value nil object when getErr nil, then List fails.
		if _, err := eval.Evaluate(ctx, admissionReqFor("CREATE", mappingObj("m1", "tenant-a", "ns", v1alpha1.NamespaceMappingTypeMapped, false))); err == nil {
			t.Fatal("list failure must fail closed")
		}
	})
}

func TestResourceAdmissionEvaluatorEbpfAgentPolicy(t *testing.T) {
	ctx := context.Background()
	disabled := &v1alpha1.EbpfAgentPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "EbpfAgentPolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
	}
	enabledValid := &v1alpha1.EbpfAgentPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "EbpfAgentPolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: "enabled"},
		Spec: v1alpha1.EbpfAgentPolicySpec{
			Enabled:                  true,
			ServiceAccountName:       "ebpf-agent",
			MinimalPrivileges:        []string{"CAP_BPF"},
			IsolatedFromOperatorRBAC: boolPtr(true),
			ImageHardeningValidated:  true,
			SecurityTestRef:          "test://hardening",
		},
	}
	enabledInvalid := &v1alpha1.EbpfAgentPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "EbpfAgentPolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: "bad"},
		Spec:       v1alpha1.EbpfAgentPolicySpec{Enabled: true},
	}
	eval := NewResourceAdmissionEvaluator(nil, bddClient())

	res, err := eval.Evaluate(ctx, admissionReqFor("CREATE", disabled))
	if err != nil || !res.Allowed || !strings.Contains(res.Reason, "disabled") {
		t.Fatalf("disabled policy must be allowed as inactive: res=%+v err=%v", res, err)
	}
	res, err = eval.Evaluate(ctx, admissionReqFor("CREATE", enabledValid))
	if err != nil || !res.Allowed {
		t.Fatalf("valid enabled policy must be allowed: res=%+v err=%v", res, err)
	}
	res, err = eval.Evaluate(ctx, admissionReqFor("CREATE", enabledInvalid))
	if err != nil || res.Allowed || !strings.Contains(res.Reason, "serviceAccountName") {
		t.Fatalf("invalid enabled policy must be denied: res=%+v err=%v", res, err)
	}
	res, err = eval.Evaluate(ctx, admissionReqFor("DELETE", enabledValid))
	if err != nil || !res.Allowed {
		t.Fatalf("policy delete must be allowed: res=%+v err=%v", res, err)
	}
}

func TestResourceAdmissionEvaluatorDelegationAndRedaction(t *testing.T) {
	ctx := context.Background()
	// Non-tenancy resources delegate to the next evaluator.
	next := &testEvaluator{result: ports.EvaluationResult{Allowed: true, Reason: "delegated allowed", PolicyId: "next"}}
	eval := NewResourceAdmissionEvaluator(next, bddClient())
	res, err := eval.Evaluate(ctx, ports.EvaluationRequest{
		Operation: "CREATE",
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]interface{}{"name": "web"},
		},
	})
	if err != nil || !res.Allowed || res.PolicyId != "next" || next.calls != 1 {
		t.Fatalf("non-tenancy resource must delegate: res=%+v err=%v calls=%d", res, err, next.calls)
	}
	// Default next is DenyAllEvaluator.
	evalDefault := &ResourceAdmissionEvaluator{Reader: bddClient()}
	if _, err := evalDefault.Evaluate(ctx, ports.EvaluationRequest{
		Operation: "CREATE",
		Object:    map[string]interface{}{"apiVersion": "v1", "kind": "Pod"},
	}); err == nil {
		t.Fatal("default next evaluator must deny fail closed")
	}
	// Kind may be identified from oldObject for DELETE requests.
	old := bddTenant("team-a", "ns-a")
	req := ports.EvaluationRequest{Operation: "DELETE", Name: old.Name, OldObject: bddMap(nil, old)}
	if kind := tenancyKindOf(nil, req.OldObject); kind != "Tenant" {
		t.Fatalf("kind from oldObject must be Tenant, got %q", kind)
	}
	if kind := tenancyKindOf(map[string]interface{}{"apiVersion": "example.com/v1", "kind": "Tenant"}, nil); kind != "" {
		t.Fatalf("foreign API group kind must not be treated as tenancy CRD, got %q", kind)
	}
	// Secret-shaped offending values are redacted from denial reasons.
	bad := bddTenant("team-secret", "ns")
	bad.Spec.MonitoringScope = "token=supersecretvalue"
	secretEval := NewResourceAdmissionEvaluator(nil, bddClient())
	res, err = secretEval.Evaluate(ctx, admissionReqFor("CREATE", bad))
	if err != nil || res.Allowed {
		t.Fatalf("invalid scope must be denied: res=%+v err=%v", res, err)
	}
	if strings.Contains(res.Reason, "supersecretvalue") {
		t.Fatalf("denial reason leaked secret-shaped value: %q", res.Reason)
	}
	if !strings.Contains(res.Reason, observabilityRedacted) {
		t.Fatalf("denial reason must use redaction marker: %q", res.Reason)
	}
}

type testEvaluator struct {
	result ports.EvaluationResult
	err    error
	calls  int
}

func (t *testEvaluator) Evaluate(context.Context, ports.EvaluationRequest) (ports.EvaluationResult, error) {
	t.calls++
	return t.result, t.err
}

const observabilityRedacted = "[REDACTED]"
