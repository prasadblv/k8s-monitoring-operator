package otel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Instrumentation webhook constants (C3-A1, SD-1).
const (
	InstrumentationWebhookPath = "/api/v1/instrumentation/mutate"
	InstrumentationWebhookName = "operator-core-instrumentation"
	DefaultImageConfigMap      = "operator-core-instrumentation-images"
	SupportedImagesKey         = "instrumentation.supportedImages"
	MutationLabelKey           = "instrumentation.monitoring.platform.io/injected"
	MutationAnnotationKey      = "instrumentation.monitoring.platform.io/injected"
	DisabledAnnotationKey      = "monitoring.platform.io/instrumentation"
)

// Allowlist holds the U15 pinned supported instrumentation images per
// language. Only digest-pinned images in this list are accepted.
type Allowlist struct {
	Images map[string][]string
}

// ParseSupportedImages parses the U15 bundle allowlist document. Accepted
// shapes: a YAML map language -> []image, or a map with the key
// instrumentation.supportedImages holding that map.
func ParseSupportedImages(raw []byte) (*Allowlist, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, fmt.Errorf("supported instrumentation images document is empty")
	}
	var doc map[string]interface{}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse instrumentation supported images: %v", err)
	}
	if nested, ok := doc[SupportedImagesKey]; ok {
		if m, ok := nested.(map[string]interface{}); ok {
			doc = m
		}
	}
	al := &Allowlist{Images: map[string][]string{}}
	for lang, v := range doc {
		langKey := strings.ToLower(strings.TrimSpace(lang))
		switch langKey {
		case "java", "python", "go", "rust":
		default:
			continue
		}
		var imgs []string
		switch t := v.(type) {
		case string:
			// ConfigMap map-form stores the list as a YAML/JSON string.
			var list []string
			if err := yaml.Unmarshal([]byte(t), &list); err == nil {
				imgs = append(imgs, list...)
			}
		case []interface{}:
			for _, item := range t {
				if s, ok := item.(string); ok {
					imgs = append(imgs, s)
				}
			}
		case map[string]interface{}:
			// support {java: {images: [...]}}
			if list, ok := t["images"].([]interface{}); ok {
				for _, item := range list {
					if s, ok := item.(string); ok {
						imgs = append(imgs, s)
					}
				}
			}
		}
		for i, img := range imgs {
			if !strings.Contains(img, "@sha256:") {
				return nil, fmt.Errorf("instrumentation image for %s[%d] must be digest-pinned", langKey, i)
			}
		}
		if len(imgs) > 0 {
			al.Images[langKey] = imgs
		}
	}
	return al, nil
}

// LanguageSupported reports whether the allowlist has images for language.
func (a *Allowlist) LanguageSupported(language string) bool {
	if a == nil {
		return false
	}
	imgs := a.Images[strings.ToLower(language)]
	return len(imgs) > 0
}

// Validate returns nil when image is allowlisted for language; an empty image
// resolves to the default allowlisted image.
func (a *Allowlist) Validate(language, image string) error {
	if a == nil {
		return fmt.Errorf("instrumentation image allowlist is unavailable")
	}
	lang := strings.ToLower(language)
	imgs, ok := a.Images[lang]
	if !ok || len(imgs) == 0 {
		return fmt.Errorf("language %q is not supported by the instrumentation allowlist", language)
	}
	if image == "" {
		return nil
	}
	for _, allowed := range imgs {
		if allowed == image {
			return nil
		}
	}
	return fmt.Errorf("image for %s is not in the pinned U15 allowlist", lang)
}

// DefaultImage returns the first allowlisted image for a language.
func (a *Allowlist) DefaultImage(language string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("instrumentation image allowlist is unavailable")
	}
	imgs := a.Images[strings.ToLower(language)]
	if len(imgs) == 0 {
		return "", fmt.Errorf("language %q is not supported by the instrumentation allowlist", language)
	}
	return imgs[0], nil
}

// LoadSupportedImages reads the allowlist ConfigMap.
func LoadSupportedImages(ctx context.Context, reader client.Reader, namespace, name string) (*Allowlist, error) {
	if reader == nil {
		return nil, fmt.Errorf("instrumentation image reader is not configured")
	}
	if namespace == "" {
		namespace = BrokerNamespace
	}
	if name == "" {
		name = DefaultImageConfigMap
	}
	cm := &corev1.ConfigMap{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, cm); err != nil {
		return nil, fmt.Errorf("read instrumentation image ConfigMap %s/%s: %v", namespace, name, observability.Redact(err.Error()))
	}
	raw := cm.Data[SupportedImagesKey]
	if raw == "" {
		raw = cm.Data["supportedImages"]
	}
	if raw == "" {
		// The whole ConfigMap data map may be the language map.
		full, err := yaml.Marshal(cm.Data)
		if err != nil {
			return nil, err
		}
		raw = string(full)
	}
	return ParseSupportedImages([]byte(raw))
}

// WorkloadRef is a workload matched by an Instrumentation selector.
type WorkloadRef struct {
	Namespace string
	Kind      string
	Name      string
	Labels    map[string]string
}

// WorkloadLister lists workloads in a namespace (metadata only).
type WorkloadLister interface {
	ListWorkloads(ctx context.Context, namespace string) ([]WorkloadRef, error)
}

// KubeWorkloadLister lists Deployments, StatefulSets and DaemonSets metadata.
type KubeWorkloadLister struct{ Reader client.Reader }

// ListWorkloads implements WorkloadLister.
func (l KubeWorkloadLister) ListWorkloads(ctx context.Context, namespace string) ([]WorkloadRef, error) {
	if l.Reader == nil {
		return nil, fmt.Errorf("workload lister is not configured")
	}
	var out []WorkloadRef
	deps := &appsv1.DeploymentList{}
	if err := l.Reader.List(ctx, deps, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for _, d := range deps.Items {
		out = append(out, WorkloadRef{Namespace: d.Namespace, Kind: "Deployment", Name: d.Name, Labels: d.Labels})
	}
	sts := &appsv1.StatefulSetList{}
	if err := l.Reader.List(ctx, sts, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for _, s := range sts.Items {
		out = append(out, WorkloadRef{Namespace: s.Namespace, Kind: "StatefulSet", Name: s.Name, Labels: s.Labels})
	}
	ds := &appsv1.DaemonSetList{}
	if err := l.Reader.List(ctx, ds, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for _, d := range ds.Items {
		out = append(out, WorkloadRef{Namespace: d.Namespace, Kind: "DaemonSet", Name: d.Name, Labels: d.Labels})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind == out[j].Kind {
			return out[i].Name < out[j].Name
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

// MatchWorkloads matches workloads in the same namespace against an
// Instrumentation selector (C3-A1 selector only matches same-namespace
// workloads).
func MatchWorkloads(instr *v1alpha1.Instrumentation, workloads []WorkloadRef) ([]WorkloadRef, error) {
	if instr == nil {
		return nil, fmt.Errorf("instrumentation is required")
	}
	var out []WorkloadRef
	for _, w := range workloads {
		if w.Namespace != "" && instr.Namespace != "" && w.Namespace != instr.Namespace {
			continue
		}
		ok, err := SelectorMatches(&instr.Spec.Selector, w.Labels)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind == out[j].Kind {
			return out[i].Name < out[j].Name
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

// ResolveConflicts returns the winning Instrumentation per workload when
// multiple Instrumentations in a namespace match it. The oldest declaration
// wins; newer conflicting declarations are returned as rejected with a clear
// reason (keeps previous).
func ResolveConflicts(instrs []v1alpha1.Instrumentation, workloads []WorkloadRef) (map[string]*v1alpha1.Instrumentation, map[string]string) {
	sorted := append([]v1alpha1.Instrumentation(nil), instrs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ti := sorted[i].CreationTimestamp.Time
		tj := sorted[j].CreationTimestamp.Time
		if ti.Equal(tj) {
			return sorted[i].Name < sorted[j].Name
		}
		return ti.Before(tj)
	})
	winners := map[string]*v1alpha1.Instrumentation{}
	conflicts := map[string]string{}
	for i := range sorted {
		ins := &sorted[i]
		if !ins.Spec.EffectiveEnabled() {
			continue
		}
		for _, w := range workloads {
			if w.Namespace != ins.Namespace {
				continue
			}
			ok, err := SelectorMatches(&ins.Spec.Selector, w.Labels)
			if err != nil || !ok {
				continue
			}
			key := w.Kind + "/" + w.Name
			if prev, exists := winners[key]; exists {
				if prev.Name != ins.Name {
					conflicts[ins.Namespace+"/"+ins.Name] = fmt.Sprintf("conflicts with older Instrumentation %q for workload %s", prev.Name, key)
				}
				continue
			}
			winners[key] = ins
		}
	}
	return winners, conflicts
}

// JSONPatchOp is one RFC 6902 patch operation.
type JSONPatchOp struct {
	Op    string      `json:"op"`
	Path  string      `json:"path"`
	Value interface{} `json:"value,omitempty"`
}

// PatchTypeJSONPatch is the admission response patch type.
const PatchTypeJSONPatch = "JSONPatch"

// MutationRequest is the Pod CREATE input for the U4 mutation evaluator.
type MutationRequest struct {
	Operation         string
	Kind              string
	Namespace         string
	Pod               *corev1.Pod
	Instrumentations  []v1alpha1.Instrumentation
	SidecarCollectors []v1alpha1.OTelCollector
	Allowlist         *Allowlist
}

// MutationDecision is the evaluator result.
type MutationDecision struct {
	Mutate              bool
	Patch               []JSONPatchOp
	Status              string // Applied, Unsupported, NotMatched, NotInjected
	Reason              string
	InstrumentationName string
	Language            string
	SidecarCollector    string
}

// MutationEvaluator evaluates Pod CREATE requests for declarative
// auto-instrumentation and sidecar collector injection. Unmatched Pods are
// returned unchanged; unsupported language/image returns no patch and an
// actionable reason. Evaluation is deterministic and idempotent.
type MutationEvaluator struct {
	Metrics *Metrics
	Clock   ports.Clock
}

// EvaluateMutation implements the evaluator.
func (e *MutationEvaluator) EvaluateMutation(req MutationRequest) MutationDecision {
	if strings.ToUpper(req.Operation) != "CREATE" || (req.Kind != "" && req.Kind != "Pod") || req.Pod == nil {
		return MutationDecision{Status: "NotMatched", Reason: "not a Pod CREATE request"}
	}
	pod := req.Pod
	if pod.Annotations != nil {
		if v := pod.Annotations[DisabledAnnotationKey]; strings.EqualFold(v, "disabled") || strings.EqualFold(v, "false") {
			return MutationDecision{Status: "NotInjected", Reason: "instrumentation disabled by pod annotation"}
		}
	}
	if pod.Labels != nil && pod.Labels[MutationLabelKey] == "true" {
		return MutationDecision{Status: "NotInjected", Reason: "pod already carries instrumentation marker"}
	}
	ns := req.Namespace
	if ns == "" {
		ns = pod.Namespace
	}
	var matched []v1alpha1.Instrumentation
	for _, ins := range req.Instrumentations {
		if !ins.Spec.EffectiveEnabled() {
			continue
		}
		if ins.Namespace != "" && ns != "" && ins.Namespace != ns {
			continue
		}
		ok, err := SelectorMatches(&ins.Spec.Selector, pod.Labels)
		if err != nil || !ok {
			continue
		}
		matched = append(matched, ins)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		ti := matched[i].CreationTimestamp.Time
		tj := matched[j].CreationTimestamp.Time
		if ti.Equal(tj) {
			return matched[i].Name < matched[j].Name
		}
		return ti.Before(tj)
	})
	var sidecarCollector *v1alpha1.OTelCollector
	for i := range req.SidecarCollectors {
		c := &req.SidecarCollectors[i]
		if c.Spec.Mode != v1alpha1.OTelCollectorModeSidecar {
			continue
		}
		if c.Namespace != "" && ns != "" && c.Namespace != ns {
			continue
		}
		if c.Spec.WorkloadSelector == nil {
			continue
		}
		ok, err := SelectorMatches(c.Spec.WorkloadSelector, pod.Labels)
		if err != nil || !ok {
			continue
		}
		if sidecarCollector == nil || c.Name < sidecarCollector.Name {
			sidecarCollector = c
		}
	}
	if len(matched) == 0 && sidecarCollector == nil {
		return MutationDecision{Status: "NotMatched", Reason: "no Instrumentation or sidecar OTelCollector matches this pod"}
	}
	patch := []JSONPatchOp{}
	decision := MutationDecision{Status: "NotMatched"}
	if len(matched) > 0 {
		ins := matched[0]
		if req.Allowlist == nil || !req.Allowlist.LanguageSupported(string(ins.Spec.Language)) {
			if e.Metrics != nil {
				e.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
			}
			return MutationDecision{
				Status: "Unsupported", Reason: fmt.Sprintf("language %q is not supported by the pinned instrumentation allowlist", ins.Spec.Language),
				InstrumentationName: ins.Name, Language: string(ins.Spec.Language),
			}
		}
		image := ins.Spec.Image
		if err := req.Allowlist.Validate(string(ins.Spec.Language), image); err != nil {
			if e.Metrics != nil {
				e.Metrics.IncInstrumentation(string(ins.Spec.Language), false)
			}
			return MutationDecision{
				Status: "Unsupported", Reason: "instrumentation image is not in the pinned allowlist",
				InstrumentationName: ins.Name, Language: string(ins.Spec.Language),
			}
		}
		if image == "" {
			defaultImg, derr := req.Allowlist.DefaultImage(string(ins.Spec.Language))
			if derr != nil {
				return MutationDecision{Status: "Unsupported", Reason: "no pinned image for language", InstrumentationName: ins.Name, Language: string(ins.Spec.Language)}
			}
			image = defaultImg
		}
		endpoint := ins.Spec.CollectorEndpoint
		if endpoint == "" {
			if sidecarCollector != nil {
				endpoint = "http://127.0.0.1:4318"
			} else {
				endpoint = fmt.Sprintf("http://otel-gateway-%s.%s.svc.cluster.local:4318", ins.Name, ns)
			}
		}
		initContainer := buildInstrumentationInitContainer(ins, image, endpoint, pod, ns)
		patch = append(patch, appendContainerPatch("/spec/initContainers", len(pod.Spec.InitContainers), initContainer)...)
		patch = append(patch, mapPatchOps("/metadata/labels", pod.Labels, map[string]string{
			MutationLabelKey: "true",
			"instrumentation.monitoring.platform.io/language": string(ins.Spec.Language),
		})...)
		patch = append(patch, mapPatchOps("/metadata/annotations", pod.Annotations, map[string]string{
			MutationAnnotationKey:                             "true",
			"instrumentation.monitoring.platform.io/language": string(ins.Spec.Language),
		})...)
		decision = MutationDecision{
			Mutate: true, Patch: patch, Status: "Applied",
			Reason:              fmt.Sprintf("auto-instrumentation injected for language %s", ins.Spec.Language),
			InstrumentationName: ins.Name, Language: string(ins.Spec.Language),
		}
		if e.Metrics != nil {
			e.Metrics.IncInstrumentation(string(ins.Spec.Language), true)
		}
	}
	if sidecarCollector != nil {
		// Deterministic sidecar config name for the collector namespace.
		opts := RenderOptions{Namespace: ns}
		tmpl, terr := renderSidecarTemplate(sidecarCollector, CollectorResourceNames(sidecarCollector.Name, sidecarCollector.Name)["sidecarConfig"], opts)
		if terr != nil {
			return MutationDecision{Status: "Unsupported", Reason: "sidecar collector template could not be rendered"}
		}
		if len(matched) == 0 {
			decision.Patch = patch
			decision.Mutate = true
		}
		decision.SidecarCollector = sidecarCollector.Name
		if decision.Status == "NotMatched" {
			decision.Status = "Applied"
			decision.Reason = "sidecar collector injected"
		}
		decision.Patch = append(decision.Patch, appendContainerPatch("/spec/containers", len(pod.Spec.Containers), tmpl.Container)...)
		decision.Patch = append(decision.Patch, appendVolumePatch(pod, tmpl.Volume)...)
		queueLimit := sidecarQueueQuantity.DeepCopy()
		decision.Patch = append(decision.Patch, appendVolumePatch(pod, corev1.Volume{
			Name: "otel-sidecar-queue",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &queueLimit},
			},
		})...)
	}
	return decision
}

func buildInstrumentationInitContainer(ins v1alpha1.Instrumentation, image, endpoint string, pod *corev1.Pod, ns string) corev1.Container {
	lang := strings.ToLower(string(ins.Spec.Language))
	env := []corev1.EnvVar{
		{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Value: endpoint},
		{Name: "OTEL_SERVICE_NAME", Value: firstNonEmpty(pod.Labels["app.kubernetes.io/name"], pod.Labels["app"], "unknown")},
		{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: fmt.Sprintf("k8s.namespace.name=%s,k8s.pod.name=%s,k8s.container.name=%s", ns, pod.Name, "instrumentation")},
	}
	switch lang {
	case "java":
		env = append(env, corev1.EnvVar{Name: "JAVA_TOOL_OPTIONS", Value: "-javaagent:/otel-auto-instrumentation/javaagent.jar"})
	case "python":
		env = append(env, corev1.EnvVar{Name: "PYTHONPATH", Value: "/otel-auto-instrumentation/python"}, corev1.EnvVar{Name: "OTEL_PYTHON_AUTO_INSTRUMENTATION_ENABLED", Value: "true"})
	case "go":
		env = append(env, corev1.EnvVar{Name: "OTEL_GO_AUTO_INSTRUMENTATION_ENABLED", Value: "true"})
	case "rust":
		env = append(env, corev1.EnvVar{Name: "OTEL_RUST_AUTO_INSTRUMENTATION_ENABLED", Value: "true"})
	}
	return corev1.Container{
		Name:            "otel-instrumentation-" + lang,
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Env:             env,
		SecurityContext: containerSecurityContext(),
		Resources:       initContainerResources,
	}
}

func appendContainerPatch(path string, existing int, container corev1.Container) []JSONPatchOp {
	if existing == 0 {
		return []JSONPatchOp{{Op: "add", Path: path, Value: []corev1.Container{container}}}
	}
	return []JSONPatchOp{{Op: "add", Path: path + "/-", Value: container}}
}

func appendVolumePatch(pod *corev1.Pod, vol corev1.Volume) []JSONPatchOp {
	for _, existing := range pod.Spec.Volumes {
		if existing.Name == vol.Name {
			return nil
		}
	}
	if len(pod.Spec.Volumes) == 0 {
		return []JSONPatchOp{{Op: "add", Path: "/spec/volumes", Value: []corev1.Volume{vol}}}
	}
	return []JSONPatchOp{{Op: "add", Path: "/spec/volumes/-", Value: vol}}
}

func mapPatchOps(path string, existing, additions map[string]string) []JSONPatchOp {
	keys := make([]string, 0, len(additions))
	for k := range additions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(existing) == 0 {
		merged := map[string]string{}
		for k, v := range additions {
			merged[k] = v
		}
		return []JSONPatchOp{{Op: "add", Path: path, Value: merged}}
	}
	ops := make([]JSONPatchOp, 0, len(keys))
	for _, k := range keys {
		if _, exists := existing[k]; exists {
			continue
		}
		ops = append(ops, JSONPatchOp{Op: "add", Path: path + "/" + escapeJSONPointer(k), Value: additions[k]})
	}
	return ops
}

func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	return strings.ReplaceAll(s, "/", "~1")
}

// InstrumentationDataReader supplies the inputs for the mutation webhook.
type InstrumentationDataReader interface {
	Instrumentations(ctx context.Context, namespace string) ([]v1alpha1.Instrumentation, error)
	SidecarCollectors(ctx context.Context, namespace string) ([]v1alpha1.OTelCollector, error)
	Allowlist(ctx context.Context) (*Allowlist, error)
}

// KubeInstrumentationDataReader reads Instrumentations/OTelCollectors from the
// shared cache and the allowlist ConfigMap from the operator namespace.
type KubeInstrumentationDataReader struct {
	Reader          client.Reader
	AllowlistNS     string
	AllowlistCMName string
}

// Instrumentations implements InstrumentationDataReader.
func (r KubeInstrumentationDataReader) Instrumentations(ctx context.Context, namespace string) ([]v1alpha1.Instrumentation, error) {
	if r.Reader == nil {
		return nil, fmt.Errorf("instrumentation reader is not configured")
	}
	list := &v1alpha1.InstrumentationList{}
	if err := r.Reader.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// SidecarCollectors implements InstrumentationDataReader.
func (r KubeInstrumentationDataReader) SidecarCollectors(ctx context.Context, namespace string) ([]v1alpha1.OTelCollector, error) {
	if r.Reader == nil {
		return nil, fmt.Errorf("collector reader is not configured")
	}
	list := &v1alpha1.OTelCollectorList{}
	if err := r.Reader.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var out []v1alpha1.OTelCollector
	for _, c := range list.Items {
		if c.Spec.Mode == v1alpha1.OTelCollectorModeSidecar {
			out = append(out, c)
		}
	}
	return out, nil
}

// Allowlist implements InstrumentationDataReader.
func (r KubeInstrumentationDataReader) Allowlist(ctx context.Context) (*Allowlist, error) {
	return LoadSupportedImages(ctx, r.Reader, r.AllowlistNS, r.AllowlistCMName)
}

// InstrumentationWebhook is the HTTP handler for the U1-owned mutating
// webhook operator-core-instrumentation. It never denies a pod; on any error
// it returns Allowed with no patch so workloads are not broken (BR2.3).
type InstrumentationWebhook struct {
	Data      InstrumentationDataReader
	Evaluator *MutationEvaluator
	Metrics   *Metrics
	Log       interface {
		Info(string, ...interface{})
		Error(error, string, ...interface{})
	}
	mu      sync.Mutex
	lastErr string
}

// ServeHTTP implements http.Handler for POST /api/v1/instrumentation/mutate.
func (w *InstrumentationWebhook) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, 4<<20))
	if err != nil || len(body) == 0 {
		w.writeReview(rw, "", false, "", nil, "invalid body")
		return
	}
	review := &admissionv1.AdmissionReview{}
	if err := json.Unmarshal(body, review); err != nil || review.Request == nil {
		w.writeReview(rw, "", false, "", nil, "malformed AdmissionReview")
		return
	}
	req := review.Request
	uid := string(req.UID)
	if req.Kind.Kind != "Pod" || req.Operation != admissionv1.Create {
		w.writeReview(rw, uid, true, "", nil, "")
		return
	}
	pod := &corev1.Pod{}
	if len(req.Object.Raw) > 0 {
		if err := json.Unmarshal(req.Object.Raw, pod); err != nil {
			w.writeReview(rw, uid, false, "", nil, "pod object could not be decoded")
			return
		}
	}
	decision, err := w.Evaluate(r.Context(), req.Namespace, pod)
	if err != nil {
		// Never deny a pod on evaluator errors; report and leave unchanged.
		if w.Metrics != nil {
			w.Metrics.IncInstrumentation("other", false)
		}
		if w.Log != nil {
			w.Log.Error(err, "instrumentation mutation evaluation failed; pod left unchanged")
		}
		w.writeReview(rw, uid, true, "", nil, "")
		return
	}
	patchType := ""
	if decision.Mutate && len(decision.Patch) > 0 {
		patchType = PatchTypeJSONPatch
	}
	w.writeReview(rw, uid, true, patchType, decision.Patch, "")
}

// Evaluate runs the evaluator against the namespace's declarations.
func (w *InstrumentationWebhook) Evaluate(ctx context.Context, namespace string, pod *corev1.Pod) (MutationDecision, error) {
	if w.Data == nil {
		return MutationDecision{}, fmt.Errorf("instrumentation data reader is not configured")
	}
	instrs, err := w.Data.Instrumentations(ctx, namespace)
	if err != nil {
		return MutationDecision{}, err
	}
	collectors, err := w.Data.SidecarCollectors(ctx, namespace)
	if err != nil {
		return MutationDecision{}, err
	}
	allow, err := w.Data.Allowlist(ctx)
	if err != nil {
		// Allowlist unavailable: do not mutate; return NotMatched-with-reason as
		// Unsupported decision rather than error so pod path stays stable.
		return MutationDecision{Status: "Unsupported", Reason: "instrumentation image allowlist unavailable"}, nil
	}
	ev := w.Evaluator
	if ev == nil {
		ev = &MutationEvaluator{Metrics: w.Metrics}
	}
	return ev.EvaluateMutation(MutationRequest{
		Operation: "CREATE", Kind: "Pod", Namespace: namespace, Pod: pod,
		Instrumentations: instrs, SidecarCollectors: collectors, Allowlist: allow,
	}), nil
}

func (w *InstrumentationWebhook) writeReview(rw http.ResponseWriter, uid string, allowed bool, patchType string, patch []JSONPatchOp, message string) {
	resp := &admissionv1.AdmissionResponse{Allowed: allowed}
	if uid != "" {
		resp.UID = k8stypes.UID(uid)
	}
	if message != "" {
		resp.Result = &metav1.Status{Status: metav1.StatusFailure, Message: observability.Redact(message)}
	}
	if patchType != "" && len(patch) > 0 {
		pt := admissionv1.PatchTypeJSONPatch
		resp.PatchType = &pt
		raw, err := json.Marshal(patch)
		if err == nil {
			resp.Patch = raw
		}
	}
	out := &admissionv1.AdmissionReview{Response: resp}
	out.TypeMeta = metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"}
	rw.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(rw).Encode(out)
}

// PodMutationID returns a stable hash for a pod mutation (tests/diagnostics).
func PodMutationID(namespace, name string) string {
	sum := sha256.Sum256([]byte(namespace + "/" + name))
	return hex.EncodeToString(sum[:8])
}

// EvaluateInstrumentation reconciles matching for an Instrumentation and
// reports whether the declaration is supported. Used by the controller.
func EvaluateInstrumentation(ins *v1alpha1.Instrumentation, allow *Allowlist) (supported bool, reason string) {
	if ins == nil {
		return false, "instrumentation is nil"
	}
	if allow == nil {
		return false, "instrumentation image allowlist is unavailable"
	}
	if err := allow.Validate(string(ins.Spec.Language), ins.Spec.Image); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// NewDistributionHashTime is a test helper producing deterministic times.
func NewDistributionHashTime(sec int64) metav1.Time { return metav1.NewTime(time.Unix(sec, 0).UTC()) }
