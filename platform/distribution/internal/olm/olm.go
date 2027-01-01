// Package olm validates OLM bundle, CSV and prerequisite structure and invokes
// the operator-sdk scorecard before artifact publish.
package olm

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/tag"
	"monitoring.platform.io/distribution/internal/yamlutil"
)

// Options configures OLM validation.
type Options struct {
	OLMDir             string
	CRDDir             string
	Version            string // expected semver without leading v; optional
	PackageName        string // optional; default monitoring-operator
	BundleMetadataPath string // optional; default <OLMDir>/bundle/metadata/annotations.yaml
}

// Report summarises a valid OLM bundle.
type Report struct {
	CSVPath      string   `json:"csvPath"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	OwnedCRDs    []string `json:"ownedCRDs"`
	PackageName  string   `json:"packageName"`
	Channels     []string `json:"channels"`
	ContainerImg string   `json:"containerImage"`
}

func strFrom(m map[string]interface{}, key string) string { return yamlutil.String(m, key) }

func securityChecks(podSC, csc map[string]interface{}, image, label string) []string {
	var errs []string
	if !strings.Contains(image, "@sha256:") {
		errs = append(errs, fmt.Sprintf("%s: image %q must be digest-pinned (@sha256:)", label, image))
	}
	if strings.Contains(image, ":latest") {
		errs = append(errs, fmt.Sprintf("%s: image %q must not use latest", label, image))
	}
	if podSC != nil {
		if v, ok := podSC["runAsNonRoot"].(bool); !ok || !v {
			errs = append(errs, fmt.Sprintf("%s: pod securityContext.runAsNonRoot must be true", label))
		}
		if seccompType(yamlutil.Map(podSC, "seccompProfile")) != "RuntimeDefault" {
			errs = append(errs, fmt.Sprintf("%s: pod securityContext.seccompProfile.type must be RuntimeDefault", label))
		}
	}
	if csc == nil {
		errs = append(errs, fmt.Sprintf("%s: container securityContext is required", label))
		return errs
	}
	if v, ok := csc["allowPrivilegeEscalation"].(bool); !ok || v {
		errs = append(errs, fmt.Sprintf("%s: allowPrivilegeEscalation must be false", label))
	}
	for _, flag := range []string{"readOnlyRootFilesystem", "runAsNonRoot"} {
		if v, ok := csc[flag].(bool); !ok || !v {
			errs = append(errs, fmt.Sprintf("%s: %s must be true", label, flag))
		}
	}
	if v, ok := csc["privileged"].(bool); ok && v {
		errs = append(errs, fmt.Sprintf("%s: privileged containers are forbidden", label))
	}
	if seccompType(yamlutil.Map(csc, "seccompProfile")) != "RuntimeDefault" {
		errs = append(errs, fmt.Sprintf("%s: seccompProfile.type must be RuntimeDefault", label))
	}
	if seccompType(yamlutil.Map(csc, "appArmorProfile")) != "RuntimeDefault" {
		errs = append(errs, fmt.Sprintf("%s: appArmorProfile.type must be RuntimeDefault", label))
	}
	caps := yamlutil.Map(csc, "capabilities")
	dropped := yamlutil.StringSlice(caps["drop"])
	if !contains(dropped, "ALL") {
		errs = append(errs, fmt.Sprintf("%s: capabilities.drop must contain ALL", label))
	}
	return errs
}

func seccompType(m map[string]interface{}) string {
	return yamlutil.String(m, "type")
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Validate checks CSV structure, install strategy, hardening, prerequisites,
// bundle metadata and owned CRD references.
func Validate(opts Options) (Report, error) {
	if opts.OLMDir == "" {
		return Report{}, fmt.Errorf("olm directory is required")
	}
	if opts.CRDDir == "" {
		return Report{}, fmt.Errorf("crd directory is required")
	}
	csvPath := filepath.Join(opts.OLMDir, "csv.yaml")
	csv, err := yamlutil.ParseOne(csvPath)
	if err != nil {
		return Report{}, fmt.Errorf("csv: %w", err)
	}
	rep := Report{CSVPath: csvPath}
	if yamlutil.String(csv, "apiVersion") != "operators.coreos.com/v1alpha1" {
		return Report{}, fmt.Errorf("csv apiVersion %q must be operators.coreos.com/v1alpha1", yamlutil.String(csv, "apiVersion"))
	}
	if yamlutil.String(csv, "kind") != "ClusterServiceVersion" {
		return Report{}, fmt.Errorf("csv kind %q must be ClusterServiceVersion", yamlutil.String(csv, "kind"))
	}
	meta := yamlutil.Map(csv, "metadata")
	rep.Name = yamlutil.String(meta, "name")
	if rep.Name == "" {
		return Report{}, fmt.Errorf("csv metadata.name is required")
	}
	ann := yamlutil.Map(meta, "annotations")
	if ann == nil {
		return Report{}, fmt.Errorf("csv metadata.annotations are required")
	}
	almExamples := yamlutil.String(ann, "alm-examples")
	var examples []map[string]interface{}
	if err := json.Unmarshal([]byte(almExamples), &examples); err != nil || len(examples) == 0 {
		return Report{}, fmt.Errorf("csv annotation alm-examples must be a non-empty JSON array")
	}
	for i, ex := range examples {
		if yamlutil.String(ex, "apiVersion") == "" || yamlutil.String(ex, "kind") == "" {
			return Report{}, fmt.Errorf("csv alm-examples[%d] requires apiVersion and kind", i)
		}
	}
	containerImage := yamlutil.String(ann, "containerImage")
	if !strings.Contains(containerImage, "@sha256:") || strings.Contains(containerImage, ":latest") {
		return Report{}, fmt.Errorf("csv annotation containerImage %q must be digest-pinned without latest", containerImage)
	}
	if err := digest.ValidateFormat(strings.SplitN(containerImage, "@", 2)[1]); err != nil {
		return Report{}, fmt.Errorf("csv containerImage digest: %w", err)
	}
	rep.ContainerImg = containerImage
	if yamlutil.String(ann, "monitoring.platform.io/license") != "Apache-2.0" {
		return Report{}, fmt.Errorf("csv annotation monitoring.platform.io/license must be Apache-2.0")
	}
	spec := yamlutil.Map(csv, "spec")
	version := yamlutil.String(spec, "version")
	if version == "" {
		return Report{}, fmt.Errorf("csv spec.version is required")
	}
	if err := tag.ValidateSemverTag("v" + version); err != nil {
		return Report{}, fmt.Errorf("csv spec.version %q is not semver", version)
	}
	rep.Version = version
	if opts.Version != "" && version != opts.Version {
		return Report{}, fmt.Errorf("csv version %q does not match release version %q", version, opts.Version)
	}
	if !strings.HasSuffix(rep.Name, "."+version) && !strings.HasSuffix(rep.Name, "-"+version) && !strings.HasSuffix(rep.Name, "v"+version) {
		return Report{}, fmt.Errorf("csv metadata.name %q must include version %q", rep.Name, version)
	}
	if yamlutil.String(yamlutil.Map(spec, "license"), "name") != "Apache-2.0" {
		return Report{}, fmt.Errorf("csv spec.license.name must be Apache-2.0")
	}
	if yamlutil.String(spec, "replaces") == "" {
		return Report{}, fmt.Errorf("csv spec.replaces is required for the upgrade path")
	}
	if yamlutil.String(spec, "displayName") == "" || yamlutil.String(spec, "description") == "" {
		return Report{}, fmt.Errorf("csv spec.displayName and spec.description are required")
	}
	install := yamlutil.Map(spec, "install")
	if yamlutil.String(install, "strategy") != "deployment" {
		return Report{}, fmt.Errorf("csv spec.install.strategy must be deployment")
	}
	installSpec := yamlutil.Map(install, "spec")
	deployments := yamlutil.Slice(installSpec, "deployments")
	if len(deployments) == 0 {
		return Report{}, fmt.Errorf("csv spec.install.spec.deployments must not be empty")
	}
	for i, d := range deployments {
		dm, _ := d.(map[string]interface{})
		name := yamlutil.String(dm, "name")
		if name == "" {
			name = fmt.Sprintf("deployment[%d]", i)
		}
		dspec := yamlutil.Map(dm, "spec")
		tpl := yamlutil.Map(dspec, "template")
		podSpec := yamlutil.Map(tpl, "spec")
		podSC := yamlutil.Map(podSpec, "securityContext")
		if podSpec == nil || yamlutil.String(podSpec, "serviceAccountName") == "" {
			return Report{}, fmt.Errorf("csv deployment %s requires a serviceAccountName", name)
		}
		containers := yamlutil.Slice(podSpec, "containers")
		if len(containers) == 0 {
			return Report{}, fmt.Errorf("csv deployment %s has no containers", name)
		}
		for j, c := range containers {
			cm, _ := c.(map[string]interface{})
			cname := yamlutil.String(cm, "name")
			if cname == "" {
				cname = fmt.Sprintf("container[%d]", j)
			}
			label := fmt.Sprintf("csv deployment %s/%s", name, cname)
			image := yamlutil.String(cm, "image")
			if image == "" {
				return Report{}, fmt.Errorf("%s: image is required", label)
			}
			if errs := securityChecks(podSC, yamlutil.Map(cm, "securityContext"), image, label); len(errs) > 0 {
				return Report{}, fmt.Errorf("%s", strings.Join(errs, "; "))
			}
		}
	}
	// Owned CRDs must exist and match generated CRD files.
	owned := yamlutil.Slice(yamlutil.Map(spec, "customresourcedefinitions"), "owned")
	if len(owned) == 0 {
		return Report{}, fmt.Errorf("csv spec.customresourcedefinitions.owned must not be empty")
	}
	for _, o := range owned {
		om, _ := o.(map[string]interface{})
		name := yamlutil.String(om, "name")
		if name == "" {
			return Report{}, fmt.Errorf("csv owned CRD entry missing name")
		}
		dot := strings.Index(name, ".")
		if dot <= 0 {
			return Report{}, fmt.Errorf("csv owned CRD %q must be <plural>.<group>", name)
		}
		plural, group := name[:dot], name[dot+1:]
		crdPath := filepath.Join(opts.CRDDir, group+"_"+plural+".yaml")
		crd, err := yamlutil.ParseOne(crdPath)
		if err != nil {
			return Report{}, fmt.Errorf("csv owned CRD %s missing at %s: %w", name, crdPath, err)
		}
		if yamlutil.String(crd, "kind") != "CustomResourceDefinition" {
			return Report{}, fmt.Errorf("owned CRD file %s is not a CustomResourceDefinition", crdPath)
		}
		crdSpec := yamlutil.Map(crd, "spec")
		if yamlutil.String(crdSpec, "group") != group {
			return Report{}, fmt.Errorf("owned CRD %s group mismatch in %s", name, crdPath)
		}
		wantVersion := yamlutil.String(om, "version")
		foundVersion := false
		if wantVersion == "" {
			return Report{}, fmt.Errorf("csv owned CRD %s missing version", name)
		}
		for _, v := range yamlutil.Slice(crdSpec, "versions") {
			vm, _ := v.(map[string]interface{})
			if yamlutil.String(vm, "name") == wantVersion {
				foundVersion = true
			}
		}
		if !foundVersion {
			return Report{}, fmt.Errorf("owned CRD %s version %s not served by %s", name, wantVersion, crdPath)
		}
		rep.OwnedCRDs = append(rep.OwnedCRDs, name)
	}
	// Prerequisite named objects for resourceNames-scoped RBAC.
	prereqsPath := filepath.Join(opts.OLMDir, "prerequisites.yaml")
	prereqDocs, err := yamlutil.ParseFile(prereqsPath)
	if err != nil {
		return Report{}, fmt.Errorf("prerequisites: %w", err)
	}
	have := map[string]bool{}
	for _, doc := range prereqDocs {
		have[yamlutil.String(doc, "kind")+"/"+yamlutil.String(yamlutil.Map(doc, "metadata"), "name")] = true
	}
	for _, want := range []string{
		"Secret/operator-webhook-tls",
		"Secret/operator-audit-anchor-signing-key",
		"ConfigMap/operator-audit-anchor-public-keys",
	} {
		if !have[want] {
			return Report{}, fmt.Errorf("prerequisites.yaml missing required object %s", want)
		}
	}
	// Bundle metadata annotations.
	metaPath := opts.BundleMetadataPath
	if metaPath == "" {
		metaPath = filepath.Join(opts.OLMDir, "bundle", "metadata", "annotations.yaml")
	}
	bm, err := yamlutil.ParseOne(metaPath)
	if err != nil {
		return Report{}, fmt.Errorf("bundle metadata: %w", err)
	}
	bAnn := yamlutil.Map(bm, "annotations")
	if bAnn == nil {
		return Report{}, fmt.Errorf("bundle metadata annotations are required")
	}
	for _, key := range []string{
		"operators.operatorframework.io.bundle.mediatype.v1",
		"operators.operatorframework.io.bundle.manifests.v1",
		"operators.operatorframework.io.bundle.metadata.v1",
		"operators.operatorframework.io.bundle.package.v1",
		"operators.operatorframework.io.bundle.channels.v1",
	} {
		if yamlutil.String(bAnn, key) == "" {
			return Report{}, fmt.Errorf("bundle metadata missing %s", key)
		}
	}
	pkg := yamlutil.String(bAnn, "operators.operatorframework.io.bundle.package.v1")
	if opts.PackageName != "" && pkg != opts.PackageName {
		return Report{}, fmt.Errorf("bundle package %q does not match expected %q", pkg, opts.PackageName)
	}
	rep.PackageName = pkg
	channels := strings.Split(yamlutil.String(bAnn, "operators.operatorframework.io.bundle.channels.v1"), ",")
	for i := range channels {
		channels[i] = strings.TrimSpace(channels[i])
	}
	rep.Channels = channels
	defaultCh := yamlutil.String(bAnn, "operators.operatorframework.io.bundle.channel.default.v1")
	if defaultCh == "" {
		return Report{}, fmt.Errorf("bundle metadata missing operators.operatorframework.io.bundle.channel.default.v1")
	}
	if !contains(channels, defaultCh) {
		return Report{}, fmt.Errorf("bundle default channel %q not listed in channels %v", defaultCh, channels)
	}
	return rep, nil
}

// StageBundle writes a standard OLM bundle directory layout from the
// repository's config/olm and CRD files for scorecard execution.
func StageBundle(opts Options, dest string) error {
	rep, err := Validate(opts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dest, "manifests"), 0o755); err != nil {
		return err
	}
	csvRaw, err := os.ReadFile(filepath.Join(opts.OLMDir, "csv.yaml"))
	if err != nil {
		return err
	}
	csvName := rep.Name + ".clusterserviceversion.yaml"
	if err := os.WriteFile(filepath.Join(dest, "manifests", csvName), csvRaw, 0o644); err != nil {
		return err
	}
	for _, owned := range rep.OwnedCRDs {
		dot := strings.Index(owned, ".")
		plural, group := owned[:dot], owned[dot+1:]
		src := filepath.Join(opts.CRDDir, group+"_"+plural+".yaml")
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, "manifests", group+"_"+plural+".yaml"), raw, 0o644); err != nil {
			return err
		}
	}
	metaPath := opts.BundleMetadataPath
	if metaPath == "" {
		metaPath = filepath.Join(opts.OLMDir, "bundle", "metadata", "annotations.yaml")
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dest, "metadata"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, "metadata", "annotations.yaml"), raw, 0o644)
}

// ScorecardResult reports the operator-sdk scorecard invocation.
type ScorecardResult struct {
	Status  string `json:"status"` // passed | skipped | failed
	Binary  string `json:"binary"`
	Message string `json:"message,omitempty"`
}

// RunScorecard executes operator-sdk scorecard against bundleDir. When the
// tool is absent it returns status "skipped" with an explicit message. Any
// non-zero exit is a failure.
func RunScorecard(bin, bundleDir string) (ScorecardResult, error) {
	if bin == "" {
		bin = "operator-sdk"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return ScorecardResult{Status: "skipped", Binary: bin, Message: "operator-sdk scorecard not installed; scorecard skipped"}, nil
	}
	cmd := exec.Command(path, "scorecard", bundleDir)
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		return ScorecardResult{Status: "failed", Binary: path, Message: msg}, fmt.Errorf("operator-sdk scorecard failed: %s: %w", msg, err)
	}
	return ScorecardResult{Status: "passed", Binary: path, Message: msg}, nil
}
