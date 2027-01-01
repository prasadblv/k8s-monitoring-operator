package otel

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Validation limits (SD-4 input bounds).
const (
	MaxQueryLength      = 10_000
	MaxLabelKeyLength   = 256
	MaxLabelValueLength = 1024
	MaxMessageBytes     = 1 << 20
	MaxRelabelRules     = 100
	MaxDownsampleRules  = 50
	MaxRetentionTiers   = 10
	MaxTopSeries        = 20
	MaxConditionMessage = 1024
)

var (
	knownReceivers = map[string]bool{
		"otlp": true, "otlp/grpc": true, "otlp/http": true, "prometheus": true,
		"filelog": true, "hostmetrics": true, "kubeletstats": true, "zipkin": true,
		"jaeger": true, "opencensus": true, "skywalking": true, "fluentforward": true,
	}
	knownExporters = map[string]bool{
		"otlp": true, "otlphttp": true, "prometheus": true, "kafka": true, "kinesis": true,
		"logging": true, "debug": true, "file": true, "prometheusremotewrite": true,
	}
	knownProcessors = map[string]bool{
		"batch": true, "memory_limiter": true, "tail_sampling": true, "head_sampling": true,
		"probabilistic_sampler": true, "resource": true, "attributes": true, "transform": true,
		"filter": true, "relabel": true, "drop": true, "downsample": true, "cardinality": true,
		"spanmetrics": true, "redaction": true, "k8sattributes": true,
	}
	labelKeyRegex   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*$`)
	queryIdentRegex = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
)

func componentType(name string) string {
	if i := strings.Index(name, "/"); i >= 0 {
		return name[:i]
	}
	return name
}

// ValidateOTelCollectorSpec validates the full OTelCollector spec including
// C3-A2/A3 fields. Errors are secret-free and name the field.
func ValidateOTelCollectorSpec(spec *v1alpha1.OTelCollectorSpec) error {
	if spec == nil {
		return fmt.Errorf("spec is required")
	}
	switch spec.Mode {
	case v1alpha1.OTelCollectorModeDaemonSet, v1alpha1.OTelCollectorModeDeployment, v1alpha1.OTelCollectorModeSidecar:
	default:
		return fmt.Errorf("spec.mode %q must be one of daemonset, deployment, sidecar", spec.Mode)
	}
	if len(spec.Receivers) == 0 {
		return fmt.Errorf("spec.receivers must contain at least one receiver")
	}
	if len(spec.Exporters) == 0 {
		return fmt.Errorf("spec.exporters must contain at least one exporter")
	}
	hasGRPC, hasHTTP := false, false
	for _, r := range spec.Receivers {
		if strings.TrimSpace(r) == "" {
			return fmt.Errorf("spec.receivers entries must be non-empty")
		}
		t := componentType(r)
		if !knownReceivers[t] {
			return fmt.Errorf("spec.receivers contains unknown receiver type %q", t)
		}
		if t == "otlp" && r == "otlp" {
			hasGRPC, hasHTTP = true, true
		}
		if r == "otlp/grpc" {
			hasGRPC = true
		}
		if r == "otlp/http" {
			hasHTTP = true
		}
	}
	if !hasGRPC || !hasHTTP {
		return fmt.Errorf("spec.receivers must include OTLP gRPC and HTTP receivers (otlp, otlp/grpc and otlp/http)")
	}
	for _, e := range spec.Exporters {
		if strings.TrimSpace(e) == "" {
			return fmt.Errorf("spec.exporters entries must be non-empty")
		}
		t := componentType(e)
		if !knownExporters[t] {
			return fmt.Errorf("spec.exporters contains unknown exporter type %q", t)
		}
	}
	if len(spec.Processors) > 0 {
		seen := map[string]bool{}
		for _, p := range spec.Processors {
			t := componentType(p)
			if !knownProcessors[t] {
				return fmt.Errorf("spec.processors contains unknown processor type %q", t)
			}
			if seen[p] {
				return fmt.Errorf("spec.processors contains duplicate processor %q", p)
			}
			seen[p] = true
		}
	}
	if spec.ResourceLimits != nil {
		if err := validateResourceLimit("resourceLimits.cpu", spec.ResourceLimits.CPU); err != nil {
			return err
		}
		if err := validateResourceLimit("resourceLimits.memory", spec.ResourceLimits.Memory); err != nil {
			return err
		}
	}
	if err := validateCardinalityLimits(spec.CardinalityLimits); err != nil {
		return err
	}
	if err := validateTraceSampling(spec.TraceSampling); err != nil {
		return err
	}
	if err := validateStreaming(spec.Streaming); err != nil {
		return err
	}
	if err := validateBatch(spec.Batch); err != nil {
		return err
	}
	if spec.Tenancy != nil && spec.Tenancy.EnrichTenantId != nil {
		_ = *spec.Tenancy.EnrichTenantId
	}
	if len(spec.RelabelingRules) > MaxRelabelRules {
		return fmt.Errorf("spec.relabelingRules exceeds maximum %d rules", MaxRelabelRules)
	}
	for i := range spec.RelabelingRules {
		if err := ValidateRelabelRule(&spec.RelabelingRules[i]); err != nil {
			return fmt.Errorf("spec.relabelingRules[%d]: %w", i, err)
		}
	}
	if len(spec.Downsampling) > MaxDownsampleRules {
		return fmt.Errorf("spec.downsampling exceeds maximum %d rules", MaxDownsampleRules)
	}
	for i := range spec.Downsampling {
		if err := ValidateDownsample(&spec.Downsampling[i]); err != nil {
			return fmt.Errorf("spec.downsampling[%d]: %w", i, err)
		}
	}
	if err := ValidateRetentionTiers(spec.RetentionTiers); err != nil {
		return err
	}
	if spec.WorkloadSelector != nil {
		if _, err := metav1.LabelSelectorAsSelector(spec.WorkloadSelector); err != nil {
			return fmt.Errorf("spec.workloadSelector is invalid: %w", err)
		}
	}
	return nil
}

func validateResourceLimit(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	// Kubernetes quantity strings: number plus optional unit suffix.
	if _, err := parseQuantity(raw); err != nil {
		return fmt.Errorf("%s %q is not a valid resource quantity", field, raw)
	}
	return nil
}

func parseQuantity(raw string) (float64, error) {
	s := strings.TrimSpace(raw)
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.' || s[i] == 'e' || s[i] == 'E' || s[i] == '+' || s[i] == '-') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("missing numeric value")
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, err
	}
	unit := s[i:]
	switch unit {
	case "", "m", "k", "M", "G", "T", "Ki", "Mi", "Gi", "Ti", "n", "u":
	default:
		return 0, fmt.Errorf("unknown unit %q", unit)
	}
	if n <= 0 {
		return 0, fmt.Errorf("must be positive")
	}
	return n, nil
}

func validateCardinalityLimits(c *v1alpha1.CardinalityLimits) error {
	if c == nil {
		return nil
	}
	if c.MaxSeriesPerTenant != nil && *c.MaxSeriesPerTenant < 1 {
		return fmt.Errorf("cardinalityLimits.maxSeriesPerTenant must be >= 1")
	}
	if c.MaxLabelCardinality != nil && *c.MaxLabelCardinality < 1 {
		return fmt.Errorf("cardinalityLimits.maxLabelCardinality must be >= 1")
	}
	switch c.OverflowAction {
	case "", v1alpha1.OverflowActionSample, v1alpha1.OverflowActionDrop, v1alpha1.OverflowActionAggregate:
	default:
		return fmt.Errorf("cardinalityLimits.overflowAction %q must be one of sample, drop, aggregate", c.OverflowAction)
	}
	return nil
}

func validateTraceSampling(t *v1alpha1.TraceSampling) error {
	if t == nil {
		return nil
	}
	switch t.Strategy {
	case "", "head", "tail", "always_on", "always_off":
	default:
		return fmt.Errorf("traceSampling.strategy %q must be one of head, tail, always_on, always_off", t.Strategy)
	}
	if t.Percentage != nil && (*t.Percentage < 0 || *t.Percentage > 100) {
		return fmt.Errorf("traceSampling.percentage must be between 0 and 100")
	}
	if (t.Strategy == "head" || t.Strategy == "tail") && t.Percentage == nil {
		// default 10 percent when omitted.
		_ = t.Percentage
	}
	seen := map[string]bool{}
	for _, k := range t.CorrelationKeys {
		if strings.TrimSpace(k) == "" || !labelKeyRegex.MatchString(k) {
			return fmt.Errorf("traceSampling.correlationKeys contains invalid key %q", k)
		}
		if seen[k] {
			return fmt.Errorf("traceSampling.correlationKeys contains duplicate key %q", k)
		}
		seen[k] = true
	}
	return nil
}

func validateStreaming(s *v1alpha1.Streaming) error {
	if s == nil {
		return nil
	}
	switch s.Backend {
	case "", "none", "kafka", "kinesis":
	default:
		return fmt.Errorf("streaming.backend %q must be one of kafka, kinesis, none", s.Backend)
	}
	if s.Endpoint != "" {
		if err := validateEndpoint("streaming.endpoint", s.Endpoint); err != nil {
			return err
		}
	}
	if s.Backend == "kinesis" && strings.TrimSpace(s.Endpoint) == "" {
		return fmt.Errorf("streaming.endpoint is required when streaming.backend=kinesis")
	}
	if s.AdapterId != "" && len(s.AdapterId) > 128 {
		return fmt.Errorf("streaming.adapterId exceeds 128 characters")
	}
	if err := v1alpha1.ValidateCredentialSecretRef("streaming.credentialSecretRef", s.CredentialSecretRef); err != nil {
		return err
	}
	return nil
}

func validateBatch(b *v1alpha1.Batch) error {
	if b == nil {
		return nil
	}
	if b.TimeoutMs != nil && *b.TimeoutMs < 1 {
		return fmt.Errorf("batch.timeoutMs must be >= 1")
	}
	if b.BatchSize != nil && *b.BatchSize < 1 {
		return fmt.Errorf("batch.batchSize must be >= 1")
	}
	if b.BackendProfile != nil {
		if err := ValidateBatchBackendRef(b.BackendProfile, "batch.backendProfile"); err != nil {
			return err
		}
	}
	return nil
}

// ValidateBatchBackendRef validates a BatchBackendRef.
func ValidateBatchBackendRef(ref *v1alpha1.BatchBackendRef, field string) error {
	if ref == nil {
		return nil
	}
	switch ref.Backend {
	case "", "oss-default", "mimir", "prometheus", "clickhouse", "s3", "minio":
	default:
		return fmt.Errorf("%s.backend %q is not a supported batch backend", field, ref.Backend)
	}
	if ref.Endpoint != "" {
		if err := validateEndpoint(field+".endpoint", ref.Endpoint); err != nil {
			return err
		}
	}
	if err := v1alpha1.ValidateCredentialSecretRef(field+".credentialSecretRef", ref.CredentialSecretRef); err != nil {
		return err
	}
	return nil
}

func validateEndpoint(field, raw string) error {
	v := strings.TrimSpace(raw)
	if v == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			return fmt.Errorf("%s must be a valid URL", field)
		}
		switch u.Scheme {
		case "http", "https", "tcp", "tls":
		default:
			return fmt.Errorf("%s has unsupported scheme %q", field, u.Scheme)
		}
		return nil
	}
	// host:port form
	host, port, ok := strings.Cut(v, ":")
	if !ok || host == "" || port == "" {
		return fmt.Errorf("%s must be a host:port or URL", field)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("%s port must be numeric", field)
	}
	return nil
}

// ValidateRelabelRule validates one C3-A2 relabel rule.
func ValidateRelabelRule(r *v1alpha1.RelabelingRule) error {
	if r == nil {
		return fmt.Errorf("rule is required")
	}
	switch r.Action {
	case "keep", "drop", "replace", "hashmod", "labeldrop", "labelkeep":
	default:
		return fmt.Errorf("action %q is not supported", r.Action)
	}
	if r.Regex != "" {
		if _, err := regexp.Compile(r.Regex); err != nil {
			return fmt.Errorf("regex is invalid: %v", err)
		}
	}
	if r.Action == "replace" && (r.TargetLabel == "" || !labelKeyRegex.MatchString(r.TargetLabel)) {
		return fmt.Errorf("replace requires a valid targetLabel")
	}
	if r.Action == "hashmod" {
		if r.Modulus == nil || *r.Modulus < 1 {
			return fmt.Errorf("hashmod requires modulus >= 1")
		}
		if r.TargetLabel == "" {
			return fmt.Errorf("hashmod requires targetLabel")
		}
	}
	for _, s := range r.SourceLabels {
		if !labelKeyRegex.MatchString(s) {
			return fmt.Errorf("sourceLabel %q is invalid", s)
		}
	}
	if len(r.Replacement) > MaxLabelValueLength {
		return fmt.Errorf("replacement exceeds %d characters", MaxLabelValueLength)
	}
	return nil
}

// ValidateDownsample validates one downsampling rule.
func ValidateDownsample(d *v1alpha1.DownsamplingRule) error {
	if d == nil {
		return fmt.Errorf("rule is required")
	}
	if d.MinAgeSeconds < 1 {
		return fmt.Errorf("minAgeSeconds must be >= 1")
	}
	if d.ResolutionSeconds < 1 {
		return fmt.Errorf("resolutionSeconds must be >= 1")
	}
	if d.ResolutionSeconds > d.MinAgeSeconds && d.MinAgeSeconds < 60 {
		return fmt.Errorf("resolutionSeconds must not exceed minAgeSeconds for short windows")
	}
	switch d.Aggregation {
	case "avg", "sum", "min", "max", "last":
	default:
		return fmt.Errorf("aggregation %q must be one of avg, sum, min, max, last", d.Aggregation)
	}
	if d.Match != "" {
		if _, err := regexp.Compile(d.Match); err != nil {
			return fmt.Errorf("match regex is invalid: %v", err)
		}
	}
	return nil
}

// ValidateRetentionTiers validates retention tiers: unique names, positive
// days and optional positive resolution.
func ValidateRetentionTiers(tiers []v1alpha1.RetentionTier) error {
	if len(tiers) > MaxRetentionTiers {
		return fmt.Errorf("retentionTiers exceeds maximum %d tiers", MaxRetentionTiers)
	}
	seen := map[string]bool{}
	for i := range tiers {
		t := &tiers[i]
		if strings.TrimSpace(t.Name) == "" {
			return fmt.Errorf("retentionTiers[%d].name is required", i)
		}
		if seen[t.Name] {
			return fmt.Errorf("retentionTiers contains duplicate name %q", t.Name)
		}
		seen[t.Name] = true
		if t.Days < 1 {
			return fmt.Errorf("retentionTiers[%d].days must be >= 1", i)
		}
		if t.ResolutionSeconds != nil && *t.ResolutionSeconds < 1 {
			return fmt.Errorf("retentionTiers[%d].resolutionSeconds must be >= 1", i)
		}
	}
	return nil
}

// ValidateInstrumentationSpec validates an Instrumentation spec (C3-A1).
func ValidateInstrumentationSpec(spec *v1alpha1.InstrumentationSpec) error {
	if spec == nil {
		return fmt.Errorf("spec is required")
	}
	sel, err := metav1.LabelSelectorAsSelector(&spec.Selector)
	if err != nil {
		return fmt.Errorf("spec.selector is invalid: %w", err)
	}
	if sel.Empty() {
		return fmt.Errorf("spec.selector must select workloads explicitly")
	}
	switch spec.Language {
	case v1alpha1.InstrumentationLanguageJava, v1alpha1.InstrumentationLanguagePython,
		v1alpha1.InstrumentationLanguageGo, v1alpha1.InstrumentationLanguageRust:
	default:
		return fmt.Errorf("spec.language %q must be one of java, python, go, rust", spec.Language)
	}
	if spec.Image != "" {
		if !strings.Contains(spec.Image, "@sha256:") {
			return fmt.Errorf("spec.image must be pinned by digest (@sha256:...)")
		}
	}
	if spec.CollectorEndpoint != "" {
		if err := validateEndpoint("spec.collectorEndpoint", spec.CollectorEndpoint); err != nil {
			return err
		}
	}
	return nil
}

// QueryLanguage identifies a parsed batch query language.
type QueryLanguage string

const (
	QueryLanguagePromQL  QueryLanguage = "promql"
	QueryLanguageLogQL   QueryLanguage = "logql"
	QueryLanguageTraceQL QueryLanguage = "traceql"
	QueryLanguageSQL     QueryLanguage = "sql"
)

var cronFieldRegex = regexp.MustCompile(`^(\*(\/[0-9]{1,2})?|[0-9]{1,2}(-[0-9]{1,2})?(\/[0-9]{1,2})?)(,(\*(\/[0-9]{1,2})?|[0-9]{1,2}(-[0-9]{1,2})?(\/[0-9]{1,2})?))*$`)

// ParseQuery validates a bounded query without executing it. It rejects empty,
// oversize, multi-statement and shell-like input (SD-4).
func ParseQuery(raw string) (QueryLanguage, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", fmt.Errorf("query must not be empty")
	}
	if len(q) > MaxQueryLength {
		return "", fmt.Errorf("query exceeds maximum %d characters", MaxQueryLength)
	}
	for _, bad := range []string{"$(", "`", "&&", "||", "> /", "rm -rf"} {
		if strings.Contains(q, bad) {
			return "", fmt.Errorf("query contains forbidden shell metacharacters")
		}
	}
	lower := strings.ToLower(q)
	switch {
	case strings.HasPrefix(lower, "promql:"):
		q = strings.TrimSpace(q[len("promql:"):])
		if q == "" || !looksLikePromQL(q) {
			return "", fmt.Errorf("promql query is invalid")
		}
		return QueryLanguagePromQL, nil
	case strings.HasPrefix(lower, "logql:"):
		q = strings.TrimSpace(q[len("logql:"):])
		if q == "" || !strings.HasPrefix(q, "{") {
			return "", fmt.Errorf("logql query must start with a label selector")
		}
		return QueryLanguageLogQL, nil
	case strings.HasPrefix(lower, "traceql:"):
		q = strings.TrimSpace(q[len("traceql:"):])
		if q == "" || !strings.HasPrefix(q, "{") {
			return "", fmt.Errorf("traceql query must start with a span selector")
		}
		return QueryLanguageTraceQL, nil
	case strings.HasPrefix(lower, "sql:"):
		q = strings.TrimSpace(q[len("sql:"):])
		if !strings.HasPrefix(strings.ToLower(q), "select ") {
			return "", fmt.Errorf("sql query must be a SELECT statement")
		}
		if strings.Contains(q, ";") {
			return "", fmt.Errorf("sql query must not contain multiple statements")
		}
		return QueryLanguageSQL, nil
	case strings.HasPrefix(lower, "select "):
		if strings.Contains(q, ";") {
			return "", fmt.Errorf("sql query must not contain multiple statements")
		}
		return QueryLanguageSQL, nil
	case strings.HasPrefix(q, "{"):
		if strings.Contains(lower, "span.") || strings.Contains(lower, "trace.") {
			return QueryLanguageTraceQL, nil
		}
		return QueryLanguageLogQL, nil
	default:
		if !looksLikePromQL(q) {
			return "", fmt.Errorf("query is not a recognised PromQL, LogQL, TraceQL or SQL query")
		}
		return QueryLanguagePromQL, nil
	}
}

func looksLikePromQL(q string) bool {
	if q == "" {
		return false
	}
	// balanced enough: reject SQL-ish keywords and require identifier/selector.
	lower := strings.ToLower(q)
	if strings.HasPrefix(lower, "select ") || strings.HasPrefix(lower, "insert ") || strings.HasPrefix(lower, "delete ") {
		return false
	}
	if strings.Count(q, "(") != strings.Count(q, ")") || strings.Count(q, "{") != strings.Count(q, "}") {
		return false
	}
	first := q
	if i := strings.IndexAny(first, "{[("); i >= 0 {
		first = first[:i]
	}
	first = strings.TrimSpace(first)
	if first != "" && strings.Contains(first, " ") {
		// e.g. rate or aggregation expression is allowed if it contains a metric.
		return strings.ContainsAny(q, "(){}") || queryIdentRegex.MatchString(strings.Fields(first)[0])
	}
	return true
}

// ValidateBatchJobSpec validates a BatchJob spec (C3-A4).
func ValidateBatchJobSpec(spec *v1alpha1.BatchJobSpec) error {
	if spec == nil {
		return fmt.Errorf("spec is required")
	}
	if err := ValidateBatchBackendRef(&spec.Backend, "spec.backend"); err != nil {
		return err
	}
	if _, err := ParseQuery(spec.Query); err != nil {
		return fmt.Errorf("spec.query invalid: %w", err)
	}
	if spec.Schedule != "" {
		if err := ValidateSchedule(spec.Schedule); err != nil {
			return fmt.Errorf("spec.schedule invalid: %w", err)
		}
	}
	if spec.BackpressurePolicy != nil {
		if spec.BackpressurePolicy.MaxConcurrentQueries != nil && *spec.BackpressurePolicy.MaxConcurrentQueries < 1 {
			return fmt.Errorf("spec.backpressurePolicy.maxConcurrentQueries must be >= 1")
		}
		if spec.BackpressurePolicy.RateLimitPerMinute != nil && *spec.BackpressurePolicy.RateLimitPerMinute < 1 {
			return fmt.Errorf("spec.backpressurePolicy.rateLimitPerMinute must be >= 1")
		}
	}
	return nil
}

// ValidateSchedule validates a 5-field cron expression or @hourly/@daily/@weekly.
func ValidateSchedule(schedule string) error {
	s := strings.TrimSpace(schedule)
	switch s {
	case "@hourly", "@daily", "@weekly":
		return nil
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return fmt.Errorf("cron schedule must have 5 fields")
	}
	limits := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, f := range fields {
		if !cronFieldRegex.MatchString(f) {
			return fmt.Errorf("invalid cron field %q", f)
		}
		if err := validateCronField(f, limits[i][0], limits[i][1]); err != nil {
			return err
		}
	}
	return nil
}

func validateCronField(field string, min, max int) error {
	for _, part := range strings.Split(field, ",") {
		base := part
		if slash := strings.Index(base, "/"); slash >= 0 {
			step, err := strconv.Atoi(base[slash+1:])
			if err != nil || step < 1 {
				return fmt.Errorf("invalid cron step in %q", part)
			}
			base = base[:slash]
		}
		if base == "*" {
			continue
		}
		if dash := strings.Index(base, "-"); dash >= 0 {
			lo, err1 := strconv.Atoi(base[:dash])
			hi, err2 := strconv.Atoi(base[dash+1:])
			if err1 != nil || err2 != nil || lo < min || hi > max || lo > hi {
				return fmt.Errorf("invalid cron range in %q", part)
			}
			continue
		}
		n, err := strconv.Atoi(base)
		if err != nil || n < min || n > max {
			return fmt.Errorf("cron value %q outside %d-%d", part, min, max)
		}
	}
	return nil
}

// NextScheduledRun computes the next run time after t for supported schedules.
func NextScheduledRun(schedule string, t time.Time) (time.Time, error) {
	s := strings.TrimSpace(schedule)
	switch s {
	case "@hourly":
		return t.Truncate(time.Hour).Add(time.Hour), nil
	case "@daily":
		y, m, d := t.Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location()), nil
	case "@weekly":
		y, m, d := t.Date()
		return time.Date(y, m, d+7, 0, 0, 0, 0, t.Location()), nil
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("cron schedule must have 5 fields")
	}
	if fields[0] == "*" && fields[1] == "*" && fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
		return t.Add(time.Minute), nil
	}
	if strings.HasPrefix(fields[0], "*/") && fields[1] == "*" && fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
		n, err := strconv.Atoi(strings.TrimPrefix(fields[0], "*/"))
		if err != nil || n < 1 || n > 59 {
			return time.Time{}, fmt.Errorf("invalid minute interval")
		}
		next := t.Truncate(time.Minute).Add(time.Duration(n) * time.Minute)
		return next, nil
	}
	if fields[0] == "0" && fields[1] == "*" && fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
		return t.Truncate(time.Hour).Add(time.Hour), nil
	}
	return time.Time{}, fmt.Errorf("schedule %q is not supported by the built-in scheduler", s)
}

// RuleGroup is a parsed rule/alert group YAML structure.
type RuleGroup struct {
	Name  string `json:"name"`
	Rules []Rule `json:"rules"`
}

// Rule is one rule entry.
type Rule struct {
	Alert  string `json:"alert,omitempty"`
	Record string `json:"record,omitempty"`
	Expr   string `json:"expr"`
}

// ParseRuleYAML parses and validates a rule/alert group document.
func ParseRuleYAML(raw []byte) ([]RuleGroup, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("rule document is empty")
	}
	if len(raw) > MaxMessageBytes {
		return nil, fmt.Errorf("rule document exceeds %d bytes", MaxMessageBytes)
	}
	var doc struct {
		Groups []RuleGroup `json:"groups"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("rule document is not valid YAML: %v", err)
	}
	if len(doc.Groups) == 0 {
		return nil, fmt.Errorf("rule document requires at least one group")
	}
	names := map[string]bool{}
	for i := range doc.Groups {
		g := &doc.Groups[i]
		if strings.TrimSpace(g.Name) == "" {
			return nil, fmt.Errorf("group[%d].name is required", i)
		}
		if names[g.Name] {
			return nil, fmt.Errorf("duplicate group name %q", g.Name)
		}
		names[g.Name] = true
		if len(g.Rules) == 0 {
			return nil, fmt.Errorf("group %q has no rules", g.Name)
		}
		for j := range g.Rules {
			r := &g.Rules[j]
			if strings.TrimSpace(r.Expr) == "" {
				return nil, fmt.Errorf("group %q rule[%d].expr is required", g.Name, j)
			}
			if _, err := ParseQuery(r.Expr); err != nil {
				return nil, fmt.Errorf("group %q rule[%d].expr invalid: %w", g.Name, j, err)
			}
			if r.Alert == "" && r.Record == "" {
				return nil, fmt.Errorf("group %q rule[%d] requires alert or record", g.Name, j)
			}
		}
	}
	return doc.Groups, nil
}

// ValidateAlertmanagerConfig validates tenant/stack routing constraints on an
// Alertmanager configuration document.
func ValidateAlertmanagerConfig(raw []byte, tenantID, stackID string) error {
	if tenantID == "" || stackID == "" {
		return fmt.Errorf("tenantID and stackID are required")
	}
	if len(raw) == 0 || len(raw) > MaxMessageBytes {
		return fmt.Errorf("alertmanager config must be non-empty and bounded")
	}
	var doc map[string]interface{}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("alertmanager config is not valid YAML: %v", err)
	}
	route, ok := doc["route"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("alertmanager config requires a route")
	}
	receiver, _ := route["receiver"].(string)
	wantPrefix := "tenant-" + tenantID + "-"
	if !strings.HasPrefix(receiver, wantPrefix) {
		return fmt.Errorf("route.receiver must use the tenant-scoped prefix %q", wantPrefix)
	}
	matchedStack, matchedTenant := false, false
	for _, m := range asAnySlice(route["matchers"]) {
		ms, _ := m.(string)
		if strings.Contains(ms, "stackId=\""+stackID+"\"") || strings.Contains(ms, "stackId="+stackID) {
			matchedStack = true
		}
		if strings.Contains(ms, "tenantId=\""+tenantID+"\"") || strings.Contains(ms, "tenantId="+tenantID) {
			matchedTenant = true
		}
	}
	if lm, ok := route["match"].(map[string]interface{}); ok {
		if v, _ := lm["stackId"].(string); v == stackID {
			matchedStack = true
		}
		if v, _ := lm["tenantId"].(string); v == tenantID {
			matchedTenant = true
		}
	}
	if !matchedStack || !matchedTenant {
		return fmt.Errorf("route must carry stackId and tenantId matchers")
	}
	return nil
}

func asAnySlice(v interface{}) []interface{} {
	s, _ := v.([]interface{})
	return s
}

// DashboardCatalog is a dashboard catalog document for validation.
type DashboardCatalog struct {
	Dashboards []DashboardEntry `json:"dashboards"`
}

// DashboardEntry is one catalog dashboard entry.
type DashboardEntry struct {
	UID   string `json:"uid"`
	Title string `json:"title"`
	Scope string `json:"scope,omitempty"`
}

// ValidateDashboardCatalog validates dashboard catalog entries.
func ValidateDashboardCatalog(raw []byte) error {
	if len(raw) == 0 || len(raw) > MaxMessageBytes {
		return fmt.Errorf("dashboard catalog must be non-empty and bounded")
	}
	var cat DashboardCatalog
	if err := yaml.Unmarshal(raw, &cat); err != nil {
		return fmt.Errorf("dashboard catalog is not valid: %v", err)
	}
	if len(cat.Dashboards) == 0 {
		return fmt.Errorf("dashboard catalog requires at least one dashboard")
	}
	seen := map[string]bool{}
	for i, d := range cat.Dashboards {
		if strings.TrimSpace(d.UID) == "" || strings.TrimSpace(d.Title) == "" {
			return fmt.Errorf("dashboard[%d] requires uid and title", i)
		}
		if seen[d.UID] {
			return fmt.Errorf("duplicate dashboard uid %q", d.UID)
		}
		seen[d.UID] = true
		if d.Scope != "" && d.Scope != "tenant" && d.Scope != "cluster" && d.Scope != "namespace" {
			return fmt.Errorf("dashboard[%d].scope %q is invalid", i, d.Scope)
		}
	}
	return nil
}

// ValidateLabels bounds label map keys/values for ingestion inputs.
func ValidateLabels(labels map[string]string) error {
	if len(labels) > 100 {
		return fmt.Errorf("label set exceeds maximum 100 labels")
	}
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		keys = append(keys, k)
		if len(k) > MaxLabelKeyLength || !labelKeyRegex.MatchString(k) {
			return fmt.Errorf("label key %q is invalid", k)
		}
		if len(v) > MaxLabelValueLength {
			return fmt.Errorf("label %q value exceeds %d characters", k, MaxLabelValueLength)
		}
	}
	sort.Strings(keys)
	_ = validation.IsQualifiedName // keep import for validation helpers used by callers
	return nil
}

// SelectorMatches returns true when labels match the label selector.
func SelectorMatches(sel *metav1.LabelSelector, lbls map[string]string) (bool, error) {
	if sel == nil {
		return false, nil
	}
	s, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return false, err
	}
	return s.Matches(labels.Set(lbls)), nil
}

// SelectorString is a helper returning a stable selector string.
func SelectorString(sel *metav1.LabelSelector) string {
	if sel == nil {
		return ""
	}
	s, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return ""
	}
	return s.String()
}
