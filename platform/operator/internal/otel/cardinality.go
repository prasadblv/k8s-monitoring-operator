package otel

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"sort"
	"sync"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// CardinalityDecision is the outcome for one observed series.
type CardinalityDecision string

const (
	DecisionAccepted   CardinalityDecision = "accepted"
	DecisionSampled    CardinalityDecision = "sampled"
	DecisionDropped    CardinalityDecision = "dropped"
	DecisionAggregated CardinalityDecision = "aggregated"
)

// CardinalityEnforcer applies per-tenant series and label-cardinality limits
// with overflow sample/drop/aggregate. Tenants have independent buckets when
// tenantIsolation is enabled so one tenant cannot starve another.
type CardinalityEnforcer struct {
	MaxSeries           int
	MaxLabelCardinality int
	OverflowAction      v1alpha1.OverflowAction
	TenantIsolation     bool
	Metrics             *Metrics
	OnOverflow          func(tenantID, reason string)

	mu     sync.Mutex
	series map[string]map[string]struct{}
	labels map[string]map[string]map[string]struct{}
}

// NewCardinalityEnforcer builds an enforcer from C3-A2 cardinality limits.
func NewCardinalityEnforcer(limits *v1alpha1.CardinalityLimits, metrics *Metrics) *CardinalityEnforcer {
	e := &CardinalityEnforcer{
		MaxSeries:           0,
		MaxLabelCardinality: 0,
		OverflowAction:      v1alpha1.OverflowActionDrop,
		TenantIsolation:     true,
		Metrics:             metrics,
		series:              map[string]map[string]struct{}{},
		labels:              map[string]map[string]map[string]struct{}{},
	}
	if limits != nil {
		if limits.MaxSeriesPerTenant != nil {
			e.MaxSeries = int(*limits.MaxSeriesPerTenant)
		}
		if limits.MaxLabelCardinality != nil {
			e.MaxLabelCardinality = int(*limits.MaxLabelCardinality)
		}
		if limits.OverflowAction != "" {
			e.OverflowAction = limits.OverflowAction
		}
		if limits.TenantIsolation != nil {
			e.TenantIsolation = *limits.TenantIsolation
		}
	}
	return e
}

func seriesBucket(tenantID string, isolated bool) string {
	if isolated {
		return tenantID
	}
	return "_shared"
}

func seriesHash(key string) uint64 {
	sum := sha256.Sum256([]byte(key))
	return binary.BigEndian.Uint64(sum[:8])
}

// Observe evaluates one series observation for tenantID. seriesKey is the
// canonical series identity; labels are the series labels for label
// cardinality checks.
func (e *CardinalityEnforcer) Observe(tenantID, seriesKey string, labels map[string]string) CardinalityDecision {
	if e == nil {
		return DecisionAccepted
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.series == nil {
		e.series = map[string]map[string]struct{}{}
	}
	if e.labels == nil {
		e.labels = map[string]map[string]map[string]struct{}{}
	}
	bucket := seriesBucket(tenantID, e.TenantIsolation)
	if e.series[bucket] == nil {
		e.series[bucket] = map[string]struct{}{}
	}
	if e.MaxSeries > 0 {
		if _, exists := e.series[bucket][seriesKey]; !exists && len(e.series[bucket]) >= e.MaxSeries {
			return e.overflowLocked(tenantID, "max_series_per_tenant", seriesKey)
		}
	}
	if e.MaxLabelCardinality > 0 && len(labels) > 0 {
		if e.labels[bucket] == nil {
			e.labels[bucket] = map[string]map[string]struct{}{}
		}
		for k, v := range labels {
			vals := e.labels[bucket][k]
			if vals == nil {
				vals = map[string]struct{}{}
				e.labels[bucket][k] = vals
			}
			if _, exists := vals[v]; !exists && len(vals) >= e.MaxLabelCardinality {
				return e.overflowLocked(tenantID, "max_label_cardinality", seriesKey)
			}
		}
		for k, v := range labels {
			e.labels[bucket][k][v] = struct{}{}
		}
	}
	e.series[bucket][seriesKey] = struct{}{}
	return DecisionAccepted
}

func (e *CardinalityEnforcer) overflowLocked(tenantID, reason, seriesKey string) CardinalityDecision {
	action := e.OverflowAction
	var decision CardinalityDecision
	switch action {
	case v1alpha1.OverflowActionSample:
		// Deterministic 1-in-10 sample of overflow series.
		if seriesHash(seriesKey)%10 == 0 {
			decision = DecisionSampled
		} else {
			decision = DecisionDropped
		}
	case v1alpha1.OverflowActionAggregate:
		decision = DecisionAggregated
	default:
		decision = DecisionDropped
	}
	if e.Metrics != nil {
		switch decision {
		case DecisionDropped:
			e.Metrics.IncSeriesDropped("cardinality", 1)
		case DecisionSampled:
			e.Metrics.IncSeriesDropped("sampling", 1)
		case DecisionAggregated:
			e.Metrics.IncSeriesDropped("cardinality", 1)
		}
	}
	if e.OnOverflow != nil {
		e.OnOverflow(tenantID, reason)
	}
	return decision
}

// TenantSeriesCount returns the current in-memory series count for a tenant
// (diagnostics/tests only; never a metric label).
func (e *CardinalityEnforcer) TenantSeriesCount(tenantID string) int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.series[seriesBucket(tenantID, e.TenantIsolation)])
}

// LabelValueCount returns the distinct value count for a label of a tenant.
func (e *CardinalityEnforcer) LabelValueCount(tenantID, label string) int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	b := e.labels[seriesBucket(tenantID, e.TenantIsolation)]
	if b == nil {
		return 0
	}
	return len(b[label])
}

// Relabel applies ordered C3-A2 relabel rules to a label set, returning the
// transformed copy. Invalid rules return an error without partial mutation.
func Relabel(labels map[string]string, rules []v1alpha1.RelabelingRule) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range labels {
		out[k] = v
	}
	compiled := make([]*regexp.Regexp, len(rules))
	for i := range rules {
		if err := ValidateRelabelRule(&rules[i]); err != nil {
			return nil, fmt.Errorf("relabelingRules[%d]: %w", i, err)
		}
		if rules[i].Regex != "" {
			re, err := regexp.Compile("^(?:" + rules[i].Regex + ")$")
			if err != nil {
				return nil, err
			}
			compiled[i] = re
		}
	}
	for i := range rules {
		r := &rules[i]
		switch r.Action {
		case "keep", "drop":
			joined := joinSourceLabels(labels, r.SourceLabels)
			match := joined != ""
			if compiled[i] != nil {
				match = compiled[i].MatchString(joined)
			} else {
				match = joined == stringsJoinReplace(r)
			}
			if r.Action == "keep" && !match {
				return map[string]string{}, nil
			}
			if r.Action == "drop" && match {
				return map[string]string{}, nil
			}
		case "replace":
			joined := joinSourceLabels(labels, r.SourceLabels)
			if compiled[i] != nil && !compiled[i].MatchString(joined) {
				continue
			}
			value := r.Replacement
			if compiled[i] != nil {
				value = compiled[i].ReplaceAllString(joined, r.Replacement)
			}
			out[r.TargetLabel] = value
		case "hashmod":
			joined := joinSourceLabels(labels, r.SourceLabels)
			h := sha256.Sum256([]byte(joined))
			mod := *r.Modulus
			if mod == 0 {
				return nil, fmt.Errorf("hashmod modulus must be >= 1")
			}
			out[r.TargetLabel] = fmt.Sprintf("%d", binary.BigEndian.Uint64(h[:8])%mod)
		case "labeldrop":
			for k := range out {
				if compiled[i] != nil && compiled[i].MatchString(k) {
					delete(out, k)
				}
			}
		case "labelkeep":
			for k := range out {
				if compiled[i] != nil && !compiled[i].MatchString(k) {
					delete(out, k)
				}
			}
		}
	}
	return out, nil
}

func stringsJoinReplace(r *v1alpha1.RelabelingRule) string {
	if r.Replacement != "" {
		return r.Replacement
	}
	return ""
}

func joinSourceLabels(labels map[string]string, sources []string) string {
	if len(sources) == 0 {
		return ""
	}
	parts := make([]string, len(sources))
	for i, s := range sources {
		parts[i] = labels[s]
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ";"
		}
		out += p
	}
	return out
}

// DownsampleMatch selects the first matching downsampling rule for a metric at
// the given age. Returns nil when no rule applies.
func DownsampleMatch(metricName string, age time.Duration, rules []v1alpha1.DownsamplingRule) (*v1alpha1.DownsamplingRule, error) {
	seconds := age.Seconds()
	for i := range rules {
		if err := ValidateDownsample(&rules[i]); err != nil {
			return nil, fmt.Errorf("downsampling[%d]: %w", i, err)
		}
		r := &rules[i]
		if float64(r.MinAgeSeconds) > seconds {
			continue
		}
		if r.Match != "" {
			re, err := regexp.Compile("^(?:" + r.Match + ")$")
			if err != nil {
				return nil, err
			}
			if !re.MatchString(metricName) {
				continue
			}
		}
		return r, nil
	}
	return nil, nil
}

// SamplePoint is one metric sample.
type SamplePoint struct {
	Timestamp time.Time
	Value     float64
}

// ApplyDownsample aggregates points into buckets of the rule's resolution.
func ApplyDownsample(points []SamplePoint, rule *v1alpha1.DownsamplingRule) ([]SamplePoint, error) {
	if rule == nil {
		return append([]SamplePoint(nil), points...), nil
	}
	if err := ValidateDownsample(rule); err != nil {
		return nil, err
	}
	if len(points) == 0 {
		return nil, nil
	}
	// Validate aggregation value even if enum bypassed.
	switch rule.Aggregation {
	case "avg", "sum", "min", "max", "last":
	default:
		return nil, fmt.Errorf("aggregation %q is not supported", rule.Aggregation)
	}
	res := time.Duration(rule.ResolutionSeconds) * time.Second
	buckets := map[int64][]float64{}
	order := []int64{}
	bucketTime := map[int64]time.Time{}
	for _, p := range points {
		b := p.Timestamp.UnixNano() / int64(res)
		if _, ok := buckets[b]; !ok {
			order = append(order, b)
			bucketTime[b] = time.Unix(0, b*int64(res)).UTC()
		}
		buckets[b] = append(buckets[b], p.Value)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]SamplePoint, 0, len(order))
	for _, b := range order {
		vals := buckets[b]
		out = append(out, SamplePoint{Timestamp: bucketTime[b], Value: aggregateValues(vals, rule.Aggregation)})
	}
	return out, nil
}

func aggregateValues(vals []float64, agg string) float64 {
	if len(vals) == 0 {
		return 0
	}
	switch agg {
	case "sum":
		s := 0.0
		for _, v := range vals {
			s += v
		}
		return s
	case "min":
		m := vals[0]
		for _, v := range vals[1:] {
			if v < m {
				m = v
			}
		}
		return m
	case "max":
		m := vals[0]
		for _, v := range vals[1:] {
			if v > m {
				m = v
			}
		}
		return m
	case "last":
		return vals[len(vals)-1]
	default: // avg
		s := 0.0
		for _, v := range vals {
			s += v
		}
		return math.Round((s/float64(len(vals)))*1e6) / 1e6
	}
}

// RetentionDecision is the routing decision for a data age.
type RetentionDecision struct {
	Tier    *v1alpha1.RetentionTier
	Expired bool
	Action  string
}

// ResolveRetentionTier selects the smallest tier whose retention covers
// ageDays. When no tier covers the age the data is expired for pipeline
// routing (storage aging remains U3, C2-A3 open).
func ResolveRetentionTier(ageDays int32, tiers []v1alpha1.RetentionTier) (RetentionDecision, error) {
	if err := ValidateRetentionTiers(tiers); err != nil {
		return RetentionDecision{}, err
	}
	if len(tiers) == 0 {
		return RetentionDecision{Action: "default-storage-retention"}, nil
	}
	sorted := append([]v1alpha1.RetentionTier(nil), tiers...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Days == sorted[j].Days {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].Days < sorted[j].Days
	})
	for i := range sorted {
		if ageDays <= sorted[i].Days {
			t := sorted[i]
			return RetentionDecision{Tier: &t, Action: "route-tier"}, nil
		}
	}
	return RetentionDecision{Expired: true, Action: "expire"}, nil
}
