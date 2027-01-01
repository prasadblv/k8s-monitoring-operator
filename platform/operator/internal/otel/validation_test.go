package otel

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestValidateOTelCollectorSpecTable(t *testing.T) {
	base := func() v1alpha1.OTelCollectorSpec {
		return v1alpha1.OTelCollectorSpec{Mode: v1alpha1.OTelCollectorModeDaemonSet, Receivers: []string{"otlp"}, Exporters: []string{"otlp"}}
	}
	cases := []struct {
		name    string
		mutate  func(*v1alpha1.OTelCollectorSpec)
		wantErr bool
	}{
		{"valid minimal", func(s *v1alpha1.OTelCollectorSpec) {}, false},
		{"nil spec", nil, true},
		{"bad mode", func(s *v1alpha1.OTelCollectorSpec) { s.Mode = "bogus" }, true},
		{"no receivers", func(s *v1alpha1.OTelCollectorSpec) { s.Receivers = nil }, true},
		{"no exporters", func(s *v1alpha1.OTelCollectorSpec) { s.Exporters = nil }, true},
		{"empty receiver entry", func(s *v1alpha1.OTelCollectorSpec) { s.Receivers = []string{""} }, true},
		{"unknown receiver", func(s *v1alpha1.OTelCollectorSpec) { s.Receivers = []string{"otlp", "mystery"} }, true},
		{"missing http receiver", func(s *v1alpha1.OTelCollectorSpec) { s.Receivers = []string{"otlp/grpc"} }, true},
		{"empty exporter entry", func(s *v1alpha1.OTelCollectorSpec) { s.Exporters = []string{""} }, true},
		{"unknown exporter", func(s *v1alpha1.OTelCollectorSpec) { s.Exporters = []string{"bogus"} }, true},
		{"unknown processor", func(s *v1alpha1.OTelCollectorSpec) { s.Processors = []string{"bogus"} }, true},
		{"duplicate processor", func(s *v1alpha1.OTelCollectorSpec) { s.Processors = []string{"batch", "batch"} }, true},
		{"valid resource limits", func(s *v1alpha1.OTelCollectorSpec) {
			s.ResourceLimits = &v1alpha1.ResourceLimits{CPU: "500m", Memory: "1Gi"}
		}, false},
		{"bad cpu quantity", func(s *v1alpha1.OTelCollectorSpec) { s.ResourceLimits = &v1alpha1.ResourceLimits{CPU: "abc"} }, true},
		{"zero memory", func(s *v1alpha1.OTelCollectorSpec) { s.ResourceLimits = &v1alpha1.ResourceLimits{Memory: "0Gi"} }, true},
		{"bad memory unit", func(s *v1alpha1.OTelCollectorSpec) { s.ResourceLimits = &v1alpha1.ResourceLimits{Memory: "1Zi"} }, true},
		{"limits minimal", func(s *v1alpha1.OTelCollectorSpec) { s.CardinalityLimits = &v1alpha1.CardinalityLimits{} }, false},
		{"bad max series", func(s *v1alpha1.OTelCollectorSpec) {
			s.CardinalityLimits = &v1alpha1.CardinalityLimits{MaxSeriesPerTenant: int32Ptr(0)}
		}, true},
		{"bad max label", func(s *v1alpha1.OTelCollectorSpec) {
			s.CardinalityLimits = &v1alpha1.CardinalityLimits{MaxLabelCardinality: int32Ptr(0)}
		}, true},
		{"bad overflow action", func(s *v1alpha1.OTelCollectorSpec) {
			s.CardinalityLimits = &v1alpha1.CardinalityLimits{OverflowAction: "explode"}
		}, true},
		{"sampling nil", func(s *v1alpha1.OTelCollectorSpec) { s.TraceSampling = &v1alpha1.TraceSampling{} }, false},
		{"bad sampling strategy", func(s *v1alpha1.OTelCollectorSpec) { s.TraceSampling = &v1alpha1.TraceSampling{Strategy: "bogus"} }, true},
		{"bad sampling percentage", func(s *v1alpha1.OTelCollectorSpec) {
			s.TraceSampling = &v1alpha1.TraceSampling{Strategy: "head", Percentage: float64Ptr(101)}
		}, true},
		{"bad correlation key", func(s *v1alpha1.OTelCollectorSpec) {
			s.TraceSampling = &v1alpha1.TraceSampling{Strategy: "head", CorrelationKeys: []string{"bad key"}}
		}, true},
		{"duplicate correlation key", func(s *v1alpha1.OTelCollectorSpec) {
			s.TraceSampling = &v1alpha1.TraceSampling{Strategy: "head", CorrelationKeys: []string{"k", "k"}}
		}, true},
		{"streaming none", func(s *v1alpha1.OTelCollectorSpec) { s.Streaming = &v1alpha1.Streaming{Backend: "none"} }, false},
		{"streaming bad backend", func(s *v1alpha1.OTelCollectorSpec) { s.Streaming = &v1alpha1.Streaming{Backend: "pulsar"} }, true},
		{"streaming bad endpoint", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kafka", Endpoint: "://bad"}
		}, true},
		{"streaming empty endpoint", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kafka", Endpoint: " "}
		}, true},
		{"streaming kinesis requires endpoint", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kinesis"}
		}, true},
		{"streaming http endpoint invalid", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kinesis", Endpoint: "http://"}
		}, true},
		{"streaming unknown scheme", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kinesis", Endpoint: "ftp://host:1"}
		}, true},
		{"streaming host port no port", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kafka", Endpoint: "kafka:abc"}
		}, true},
		{"streaming adapter id too long", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "none", AdapterId: string(make([]byte, 200))}
		}, true},
		{"streaming credential ref invalid", func(s *v1alpha1.OTelCollectorSpec) {
			s.Streaming = &v1alpha1.Streaming{Backend: "kafka", CredentialSecretRef: &v1alpha1.CredentialSecretRef{Name: "Bad_Name"}}
		}, true},
		{"batch bad timeout", func(s *v1alpha1.OTelCollectorSpec) { s.Batch = &v1alpha1.Batch{TimeoutMs: int32Ptr(0)} }, true},
		{"batch bad size", func(s *v1alpha1.OTelCollectorSpec) { s.Batch = &v1alpha1.Batch{BatchSize: int32Ptr(0)} }, true},
		{"batch bad backend", func(s *v1alpha1.OTelCollectorSpec) {
			s.Batch = &v1alpha1.Batch{BackendProfile: &v1alpha1.BatchBackendRef{Backend: "snowflake"}}
		}, true},
		{"batch valid backend", func(s *v1alpha1.OTelCollectorSpec) {
			s.Batch = &v1alpha1.Batch{BackendProfile: &v1alpha1.BatchBackendRef{Backend: "oss-default", Endpoint: "https://mimir.ns.svc.cluster.local:8446"}}
		}, false},
		{"tenancy explicit false", func(s *v1alpha1.OTelCollectorSpec) { s.Tenancy = &v1alpha1.Tenancy{EnrichTenantId: boolPtr(false)} }, false},
		{"too many relabel rules", func(s *v1alpha1.OTelCollectorSpec) {
			for i := 0; i < MaxRelabelRules+1; i++ {
				s.RelabelingRules = append(s.RelabelingRules, v1alpha1.RelabelingRule{Action: "labeldrop", Regex: "x"})
			}
		}, true},
		{"bad relabel rule", func(s *v1alpha1.OTelCollectorSpec) {
			s.RelabelingRules = []v1alpha1.RelabelingRule{{Action: "nope"}}
		}, true},
		{"too many downsampling rules", func(s *v1alpha1.OTelCollectorSpec) {
			for i := 0; i < MaxDownsampleRules+1; i++ {
				s.Downsampling = append(s.Downsampling, v1alpha1.DownsamplingRule{MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "avg"})
			}
		}, true},
		{"bad downsampling rule", func(s *v1alpha1.OTelCollectorSpec) {
			s.Downsampling = []v1alpha1.DownsamplingRule{{MinAgeSeconds: 0, ResolutionSeconds: 300, Aggregation: "avg"}}
		}, true},
		{"bad retention tiers", func(s *v1alpha1.OTelCollectorSpec) {
			s.RetentionTiers = []v1alpha1.RetentionTier{{Name: "", Days: 1}}
		}, true},
		{"valid retention tiers", func(s *v1alpha1.OTelCollectorSpec) {
			s.RetentionTiers = []v1alpha1.RetentionTier{{Name: "raw", Days: 7}}
		}, false},
		{"invalid workload selector", func(s *v1alpha1.OTelCollectorSpec) {
			s.WorkloadSelector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "a", Operator: "Bad"}}}
		}, true},
		{"valid workload selector", func(s *v1alpha1.OTelCollectorSpec) {
			s.WorkloadSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "x"}}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var spec *v1alpha1.OTelCollectorSpec
			if tc.mutate != nil {
				s := base()
				tc.mutate(&s)
				spec = &s
			}
			err := ValidateOTelCollectorSpec(spec)
			if tc.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateInstrumentationAndBatch(t *testing.T) {
	insCases := []struct {
		name    string
		spec    *v1alpha1.InstrumentationSpec
		wantErr bool
	}{
		{"nil", nil, true},
		{"empty selector", &v1alpha1.InstrumentationSpec{Language: "java"}, true},
		{"bad selector", &v1alpha1.InstrumentationSpec{Selector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "a", Operator: "Bogus"}}}, Language: "java"}, true},
		{"bad language", &v1alpha1.InstrumentationSpec{Selector: metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, Language: "ruby"}, true},
		{"unpinned image", &v1alpha1.InstrumentationSpec{Selector: metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, Language: "go", Image: "repo/img:latest"}, true},
		{"bad endpoint", &v1alpha1.InstrumentationSpec{Selector: metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, Language: "go", CollectorEndpoint: "http://"}, true},
		{"valid", &v1alpha1.InstrumentationSpec{Selector: metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, Language: "rust", Image: "repo/img@sha256:aa", CollectorEndpoint: "http://collector:4318"}, false},
	}
	for _, tc := range insCases {
		t.Run("ins/"+tc.name, func(t *testing.T) {
			err := ValidateInstrumentationSpec(tc.spec)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
	jobCases := []struct {
		name    string
		spec    *v1alpha1.BatchJobSpec
		wantErr bool
	}{
		{"nil", nil, true},
		{"no query", &v1alpha1.BatchJobSpec{Query: ""}, true},
		{"bad query", &v1alpha1.BatchJobSpec{Query: "delete from x"}, true},
		{"bad schedule", &v1alpha1.BatchJobSpec{Query: "promql: up", Schedule: "bad schedule"}, true},
		{"bad concurrency", &v1alpha1.BatchJobSpec{Query: "promql: up", BackpressurePolicy: &v1alpha1.BackpressurePolicy{MaxConcurrentQueries: int32Ptr(0)}}, true},
		{"bad rate", &v1alpha1.BatchJobSpec{Query: "promql: up", BackpressurePolicy: &v1alpha1.BackpressurePolicy{RateLimitPerMinute: int32Ptr(0)}}, true},
		{"valid ops job", &v1alpha1.BatchJobSpec{Backend: v1alpha1.BatchBackendRef{Backend: "oss-default"}, Query: "select count(*) from metrics", Schedule: "* * * * *", BackpressurePolicy: &v1alpha1.BackpressurePolicy{MaxConcurrentQueries: int32Ptr(2), RateLimitPerMinute: int32Ptr(300)}}, false},
	}
	for _, tc := range jobCases {
		t.Run("job/"+tc.name, func(t *testing.T) {
			err := ValidateBatchJobSpec(tc.spec)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestRelabelDownsampleRuleValidationAndQueries(t *testing.T) {
	relabelCases := []struct {
		rule    v1alpha1.RelabelingRule
		wantErr bool
	}{
		{v1alpha1.RelabelingRule{Action: "keep", SourceLabels: []string{"a"}, Regex: "(.*)"}, false},
		{v1alpha1.RelabelingRule{Action: "drop", Regex: "("}, true},
		{v1alpha1.RelabelingRule{Action: "replace"}, true},
		{v1alpha1.RelabelingRule{Action: "replace", TargetLabel: "tgt", SourceLabels: []string{"x"}, Regex: "(.*)"}, false},
		{v1alpha1.RelabelingRule{Action: "hashmod", TargetLabel: "m"}, true},
		{v1alpha1.RelabelingRule{Action: "hashmod", TargetLabel: "m", Modulus: uint64Ptr(4)}, false},
		{v1alpha1.RelabelingRule{Action: "labeldrop"}, false},
		{v1alpha1.RelabelingRule{Action: "labelkeep", Regex: "a"}, false},
		{v1alpha1.RelabelingRule{Action: "keep", SourceLabels: []string{"bad label"}}, true},
		{v1alpha1.RelabelingRule{Action: "bogus"}, true},
	}
	for _, tc := range relabelCases {
		err := ValidateRelabelRule(&tc.rule)
		if (err != nil) != tc.wantErr {
			t.Fatalf("rule %+v err=%v wantErr=%v", tc.rule, err, tc.wantErr)
		}
	}
	if ValidateRelabelRule(nil) == nil {
		t.Fatal("nil relabel rule must fail")
	}
	if ValidateDownsample(nil) == nil {
		t.Fatal("nil downsample rule must fail")
	}
	if ValidateDownsample(&v1alpha1.DownsamplingRule{MinAgeSeconds: 1, ResolutionSeconds: 300, Aggregation: "avg"}) == nil {
		t.Fatal("resolution exceeding short window must fail")
	}
	if err := ValidateDownsample(&v1alpha1.DownsamplingRule{MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "sum", Match: "("}); err == nil {
		t.Fatal("bad regex must fail")
	}
	if err := ValidateDownsample(&v1alpha1.DownsamplingRule{MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "median"}); err == nil {
		t.Fatal("bad aggregation must fail")
	}
	if ValidateDownsample(&v1alpha1.DownsamplingRule{MinAgeSeconds: 3600, ResolutionSeconds: 300, Aggregation: "max"}) != nil {
		t.Fatal("valid downsample rejected")
	}
	if err := ValidateRetentionTiers(make([]v1alpha1.RetentionTier, MaxRetentionTiers+1)); err == nil {
		t.Fatal("too many tiers must fail")
	}
	if err := ValidateRetentionTiers([]v1alpha1.RetentionTier{{Name: "a", Days: 0}}); err == nil {
		t.Fatal("zero days must fail")
	}
	if err := ValidateRetentionTiers([]v1alpha1.RetentionTier{{Name: "a", Days: 1, ResolutionSeconds: int32Ptr(0)}}); err == nil {
		t.Fatal("zero resolution must fail")
	}
}

func TestParseQueryLanguagesAndScheduling(t *testing.T) {
	queries := []struct {
		q       string
		lang    QueryLanguage
		wantErr bool
	}{
		{"promql: sum(rate(http_requests_total[5m]))", QueryLanguagePromQL, false},
		{"promql: ", QueryLanguagePromQL, true},
		{"logql: {app=\"x\"} |= \"err\"", QueryLanguageLogQL, false},
		{"logql: app=\"x\"", QueryLanguageLogQL, true},
		{"traceql: {span.name=\"x\"}", QueryLanguageTraceQL, false},
		{"traceql: span", QueryLanguageTraceQL, true},
		{"sql: select count(*) from t", QueryLanguageSQL, false},
		{"sql: delete from t", QueryLanguageSQL, true},
		{"sql: select 1; select 2", QueryLanguageSQL, true},
		{"select * from metrics limit 10", QueryLanguageSQL, false},
		{"{app=\"x\"} | json", QueryLanguageLogQL, false},
		{"{span.; }", QueryLanguageTraceQL, false},
		{"up", QueryLanguagePromQL, false},
		{"", "", true},
		{"delete from x", "", true},
		{"$(rm -rf /)", "", true},
		{"sum(up", "", true},
		{"select count(*) from metrics", QueryLanguageSQL, false},
	}
	for _, tc := range queries {
		lang, err := ParseQuery(tc.q)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParseQuery(%q) err=%v wantErr=%v", tc.q, err, tc.wantErr)
		}
		if !tc.wantErr && lang != tc.lang {
			t.Fatalf("ParseQuery(%q) lang=%s want %s", tc.q, lang, tc.lang)
		}
	}
	if _, err := ParseQuery("promql: " + string(make([]byte, MaxQueryLength+10))); err == nil {
		t.Fatal("oversize query must fail")
	}
	if _, err := ParseQuery("select * from t; drop table t"); err == nil {
		t.Fatal("multi-statement SQL must fail")
	}
	for _, s := range []string{"@hourly", "@daily", "@weekly", "*/5 * * * *", "0 * * * *", "* * * * *"} {
		if err := ValidateSchedule(s); err != nil {
			t.Fatalf("schedule %q rejected: %v", s, err)
		}
		if _, err := NextScheduledRun(s, timeRef()); err != nil {
			t.Fatalf("next run %q failed: %v", s, err)
		}
	}
	for _, s := range []string{"bad", "1 2 3", "61 * * * *"} {
		if err := ValidateSchedule(s); err == nil {
			t.Fatalf("schedule %q should fail", s)
		}
	}
	if _, err := NextScheduledRun("bad", timeRef()); err == nil {
		t.Fatal("bad schedule next run must fail")
	}
	if _, err := NextScheduledRun("*/99 * * * *", timeRef()); err == nil {
		t.Fatal("invalid interval must fail")
	}
	if _, err := NextScheduledRun("0 5 * * *", timeRef()); err == nil {
		t.Fatal("unsupported built-in schedule must fail")
	}
}

func TestParseRuleYAMLAlertmanagerDashboardAndLabels(t *testing.T) {
	goodRules := []byte("groups:\n  - name: g1\n    rules:\n      - alert: High\n        expr: up == 0\n")
	groups, err := ParseRuleYAML(goodRules)
	if err != nil || len(groups) != 1 {
		t.Fatalf("parse rules: %v %+v", err, groups)
	}
	for _, raw := range []string{
		"",
		"groups: []",
		"groups:\n  - name: ''\n    rules:\n      - alert: a\n        expr: up",
		"groups:\n  - name: g\n    rules: []",
		"groups:\n  - name: g\n    rules:\n      - alert: a\n        expr: ''",
		"groups:\n  - name: g\n    rules:\n      - alert: a\n        expr: $(bad)",
		"groups:\n  - name: g\n    rules:\n      - expr: up",
		"groups:\n  - name: g\n    rules:\n      - alert: a\n        expr: up\n  - name: g\n    rules:\n      - alert: b\n        expr: up",
		"not: [valid",
	} {
		if _, err := ParseRuleYAML([]byte(raw)); err == nil {
			t.Fatalf("expected rule parse error for %q", raw)
		}
	}
	// Alertmanager config validation.
	goodAM := []byte("route:\n  receiver: tenant-t1-\n  matchers:\n    - 'tenantId=\"t1\"'\n    - 'stackId=\"s1\"'\n")
	if err := ValidateAlertmanagerConfig(goodAM, "t1", "s1"); err != nil {
		t.Fatalf("good alertmanager config: %v", err)
	}
	matchAM := []byte("route:\n  receiver: tenant-t1-\n  match:\n    tenantId: t1\n    stackId: s1\n")
	if err := ValidateAlertmanagerConfig(matchAM, "t1", "s1"); err != nil {
		t.Fatalf("match alertmanager config: %v", err)
	}
	for _, tc := range []struct{ raw, tenant, stack string }{
		{"", "t1", "s1"},
		{"route: {}", "t1", "s1"},
		{"route:\n  receiver: other\n  match: {tenantId: t1, stackId: s1}", "t1", "s1"},
		{"route:\n  receiver: tenant-t1-\n  match: {tenantId: t1}", "t1", "s1"},
		{"not: [valid", "t1", "s1"},
		{"route:\n  receiver: tenant-t1-", "t1", ""},
	} {
		if err := ValidateAlertmanagerConfig([]byte(tc.raw), tc.tenant, tc.stack); err == nil {
			t.Fatalf("expected alertmanager validation error for %q", tc.raw)
		}
	}
	// Dashboard catalog validation.
	goodCat := []byte("dashboards:\n  - uid: d1\n    title: T\n    scope: tenant\n")
	if err := ValidateDashboardCatalog(goodCat); err != nil {
		t.Fatalf("good catalog: %v", err)
	}
	for _, raw := range []string{
		"", "dashboards: []",
		"dashboards:\n  - uid: ''\n    title: T",
		"dashboards:\n  - uid: d1\n    title: T\n  - uid: d1\n    title: T2",
		"dashboards:\n  - uid: d1\n    title: T\n    scope: global",
	} {
		if err := ValidateDashboardCatalog([]byte(raw)); err == nil {
			t.Fatalf("expected dashboard validation error for %q", raw)
		}
	}
	// Label validation.
	if err := ValidateLabels(map[string]string{"pod": "p1"}); err != nil {
		t.Fatalf("valid labels: %v", err)
	}
	if err := ValidateLabels(map[string]string{"bad key": "v"}); err == nil {
		t.Fatal("bad label key must fail")
	}
	if err := ValidateLabels(map[string]string{"k": string(make([]byte, MaxLabelValueLength+1))}); err == nil {
		t.Fatal("oversize label value must fail")
	}
	many := map[string]string{}
	for i := 0; i < 101; i++ {
		many[string(rune('a'+i%26))+string(rune('a'+i/26))] = "v"
	}
	if err := ValidateLabels(many); err == nil {
		t.Fatal("too many labels must fail")
	}
	// Credential ref validation.
	if err := v1alpha1.ValidateCredentialSecretRef("x", &v1alpha1.CredentialSecretRef{Name: ""}); err == nil {
		t.Fatal("empty name must fail")
	}
	if err := v1alpha1.ValidateCredentialSecretRef("x", &v1alpha1.CredentialSecretRef{Name: "a-"}); err == nil {
		t.Fatal("trailing dash must fail")
	}
	if err := v1alpha1.ValidateCredentialSecretRef("x", &v1alpha1.CredentialSecretRef{Name: "ok", Key: string(make([]byte, 300))}); err == nil {
		t.Fatal("long key must fail")
	}
	if err := v1alpha1.ValidateCredentialSecretRef("x", &v1alpha1.CredentialSecretRef{Name: "ok", Key: "k"}); err != nil {
		t.Fatalf("valid credential ref: %v", err)
	}
	if err := ValidateBatchBackendRef(&v1alpha1.BatchBackendRef{Backend: "oss-default", Endpoint: "https://clickhouse.ns.svc.cluster.local:8123"}, "b"); err != nil {
		t.Fatalf("valid backend ref: %v", err)
	}
	if err := ValidateBatchBackendRef(&v1alpha1.BatchBackendRef{Backend: "oss-default", Endpoint: "bad"}, "b"); err == nil {
		t.Fatal("bad endpoint must fail")
	}
	// Selector helpers.
	if ok, _ := SelectorMatches(nil, map[string]string{"a": "b"}); ok {
		t.Fatal("nil selector must not match")
	}
	if ok, err := SelectorMatches(&metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, map[string]string{"a": "b"}); err != nil || !ok {
		t.Fatalf("selector should match: %v %v", ok, err)
	}
	if SelectorString(&metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}) == "" {
		t.Fatal("selector string empty")
	}
	if SelectorString(nil) != "" {
		t.Fatal("nil selector string must be empty")
	}
	// Effective helper defaults.
	spec := &v1alpha1.OTelCollectorSpec{}
	if !spec.EffectiveEnrichTenantID() || spec.EffectiveStreamingBackend() != "none" || spec.EffectiveOverflowAction() != v1alpha1.OverflowActionDrop || !spec.EffectiveBatchEnabled() {
		t.Fatal("default helpers wrong")
	}
	if (&v1alpha1.BatchBackendRef{}).EffectiveBackend() != "oss-default" {
		t.Fatal("backend default wrong")
	}
	if (&v1alpha1.BackpressurePolicy{}).EffectiveMaxConcurrent() != 2 {
		t.Fatal("max concurrent default wrong")
	}
	ctx := context.Background()
	_ = ctx
}
