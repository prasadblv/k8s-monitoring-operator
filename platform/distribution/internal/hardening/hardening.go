// Package hardening asserts securityContext defaults, digest pinning, absence
// of latest tags and absence of privileged containers in packaged manifests.
package hardening

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/yamlutil"
)

var latestImageLine = regexp.MustCompile(`(?i)(image|containerImage|repository|tag)\s*["']?\s*[:=]\s*["']?([^"'\s,#]+)`)
var quotedLatest = regexp.MustCompile(`"(image|containerImage|repository|tag)"\s*:\s*"([^"]+)"`)

// CheckImageRef validates that an image reference is digest-pinned and not latest.
func CheckImageRef(image, label string) []string {
	var errs []string
	if !strings.Contains(image, "@sha256:") {
		errs = append(errs, fmt.Sprintf("%s: image %q must be pinned by @sha256 digest", label, image))
		return errs
	}
	dig := image[strings.LastIndex(image, "@")+1:]
	if err := digest.ValidateFormat(dig); err != nil {
		errs = append(errs, fmt.Sprintf("%s: image %q has invalid digest: %v", label, image, err))
	}
	if strings.Contains(image, ":latest") {
		errs = append(errs, fmt.Sprintf("%s: image %q must not use the latest tag", label, image))
	}
	return errs
}

func asMap(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	return m
}

// ValidatePodSpec checks pod and container securityContext hardening.
func ValidatePodSpec(podSpec map[string]interface{}, label string) []string {
	var errs []string
	if podSpec == nil {
		return []string{fmt.Sprintf("%s: pod spec is missing", label)}
	}
	for _, banned := range []string{"hostNetwork", "hostPID", "hostIPC"} {
		if v, ok := podSpec[banned].(bool); ok && v {
			errs = append(errs, fmt.Sprintf("%s: %s is forbidden", label, banned))
		}
	}
	podSC := asMap(podSpec["securityContext"])
	if podSC == nil {
		errs = append(errs, fmt.Sprintf("%s: pod securityContext is required", label))
	} else {
		if v, ok := podSC["runAsNonRoot"].(bool); !ok || !v {
			errs = append(errs, fmt.Sprintf("%s: pod securityContext.runAsNonRoot must be true", label))
		}
		if asString(asMap(podSC["seccompProfile"])["type"]) != "RuntimeDefault" {
			errs = append(errs, fmt.Sprintf("%s: pod securityContext.seccompProfile.type must be RuntimeDefault", label))
		}
		if uid, ok := podSC["runAsUser"]; ok && fmt.Sprint(uid) == "0" {
			errs = append(errs, fmt.Sprintf("%s: pod securityContext.runAsUser must not be root", label))
		}
	}
	checkContainers := func(key string) {
		for i, raw := range asSlice(podSpec[key]) {
			cm := asMap(raw)
			name := asString(cm["name"])
			if name == "" {
				name = fmt.Sprintf("%s[%d]", key, i)
			}
			clabel := label + "/" + name
			if asString(cm["name"]) == "" {
				errs = append(errs, fmt.Sprintf("%s: container name is required", clabel))
			}
			image := asString(cm["image"])
			if image == "" {
				errs = append(errs, fmt.Sprintf("%s: container image is required", clabel))
			} else {
				errs = append(errs, CheckImageRef(image, clabel)...)
			}
			sc := asMap(cm["securityContext"])
			if sc == nil {
				errs = append(errs, fmt.Sprintf("%s: container securityContext is required", clabel))
				continue
			}
			if v, ok := sc["allowPrivilegeEscalation"].(bool); !ok || v {
				errs = append(errs, fmt.Sprintf("%s: allowPrivilegeEscalation must be false", clabel))
			}
			for _, flag := range []string{"readOnlyRootFilesystem", "runAsNonRoot"} {
				if v, ok := sc[flag].(bool); !ok || !v {
					errs = append(errs, fmt.Sprintf("%s: %s must be true", clabel, flag))
				}
			}
			if v, ok := sc["privileged"].(bool); ok && v {
				errs = append(errs, fmt.Sprintf("%s: privileged containers are forbidden", clabel))
			}
			if asString(asMap(sc["seccompProfile"])["type"]) != "RuntimeDefault" {
				errs = append(errs, fmt.Sprintf("%s: seccompProfile.type must be RuntimeDefault", clabel))
			}
			if asString(asMap(sc["appArmorProfile"])["type"]) != "RuntimeDefault" {
				errs = append(errs, fmt.Sprintf("%s: appArmorProfile.type must be RuntimeDefault", clabel))
			}
			caps := asMap(sc["capabilities"])
			dropped := yamlutil.StringSlice(caps["drop"])
			hasAll := false
			for _, d := range dropped {
				if d == "ALL" {
					hasAll = true
				}
			}
			if !hasAll {
				errs = append(errs, fmt.Sprintf("%s: capabilities.drop must contain ALL", clabel))
			}
			if uid, ok := sc["runAsUser"]; ok && fmt.Sprint(uid) == "0" {
				errs = append(errs, fmt.Sprintf("%s: runAsUser must not be root", clabel))
			}
		}
	}
	checkContainers("containers")
	checkContainers("initContainers")
	if len(asSlice(podSpec["containers"])) == 0 {
		errs = append(errs, fmt.Sprintf("%s: no containers defined", label))
	}
	return errs
}

func asSlice(v interface{}) []interface{} {
	s, _ := v.([]interface{})
	return s
}

func asString(v interface{}) string {
	s, _ := v.(string)
	return s
}

// ValidateManifestFile checks Deployments/StatefulSets/DaemonSets and OLM CSV
// deployment specs in a YAML manifest file.
func ValidateManifestFile(path string) []string {
	docs, err := yamlutil.ParseFile(path)
	if err != nil {
		return []string{err.Error()}
	}
	var errs []string
	for _, doc := range docs {
		kind := asString(doc["kind"])
		name := asString(asMap(doc["metadata"])["name"])
		switch kind {
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet":
			spec := asMap(asMap(asMap(doc["spec"])["template"])["spec"])
			errs = append(errs, ValidatePodSpec(spec, fmt.Sprintf("%s %s (%s)", kind, name, path))...)
		case "ClusterServiceVersion":
			ann := asMap(asMap(doc["metadata"])["annotations"])
			if ci := asString(ann["containerImage"]); ci != "" {
				errs = append(errs, CheckImageRef(ci, fmt.Sprintf("CSV %s containerImage", name))...)
			}
			installSpec := asMap(asMap(asMap(doc["spec"])["install"])["spec"])
			for _, d := range asSlice(installSpec["deployments"]) {
				dm := asMap(d)
				dname := asString(dm["name"])
				podSpec := asMap(asMap(asMap(dm["spec"])["template"])["spec"])
				errs = append(errs, ValidatePodSpec(podSpec, fmt.Sprintf("CSV %s deployment %s", name, dname))...)
			}
		}
	}
	return errs
}

// ValidateHelmChart checks chart values/templates for digest pinning and
// hardened securityContext defaults.
func ValidateHelmChart(chartDir string) []string {
	var errs []string
	chartPath := filepath.Join(chartDir, "Chart.yaml")
	chart, err := yamlutil.ParseOne(chartPath)
	if err != nil {
		return []string{err.Error()}
	}
	if yamlutil.String(chart, "license") != "Apache-2.0" {
		errs = append(errs, fmt.Sprintf("%s: license must be Apache-2.0", chartPath))
	}
	valuesPath := filepath.Join(chartDir, "values.yaml")
	values, err := yamlutil.ParseOne(valuesPath)
	if err != nil {
		errs = append(errs, err.Error())
	} else {
		image := yamlutil.Map(values, "image")
		dig := yamlutil.String(image, "digest")
		if err := digest.ValidateFormat(dig); err != nil {
			errs = append(errs, fmt.Sprintf("%s: image.digest must be a sha256 digest: %v", valuesPath, err))
		}
		if strings.Contains(yamlutil.String(image, "repository"), ":latest") || strings.Contains(yamlutil.String(image, "tag"), "latest") {
			errs = append(errs, fmt.Sprintf("%s: image must not use latest", valuesPath))
		}
	}
	tplPath := filepath.Join(chartDir, "templates", "deployment.yaml")
	raw, err := os.ReadFile(tplPath)
	if err != nil {
		errs = append(errs, fmt.Sprintf("read %s: %v", tplPath, err))
		return errs
	}
	tpl := string(raw)
	for _, want := range []string{
		"runAsNonRoot: true",
		"readOnlyRootFilesystem: true",
		"allowPrivilegeEscalation: false",
		`drop: ["ALL"]`,
		"seccompProfile",
		"appArmorProfile",
		"@{{",
		".Values.image.digest",
	} {
		if !strings.Contains(tpl, want) {
			errs = append(errs, fmt.Sprintf("%s: missing hardened setting %q", tplPath, want))
		}
	}
	if strings.Contains(tpl, ":latest") {
		errs = append(errs, fmt.Sprintf("%s: must not contain latest tag", tplPath))
	}
	return errs
}

func walkFiles(paths []string, exts map[string]bool) ([]string, error) {
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", p, err)
		}
		if !info.IsDir() {
			if exts[strings.ToLower(filepath.Ext(p))] {
				files = append(files, p)
			}
			continue
		}
		err = filepath.WalkDir(p, func(fp string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symlink not allowed: %s", fp)
			}
			if exts[strings.ToLower(filepath.Ext(fp))] {
				files = append(files, fp)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// CheckNoLatest scans YAML/JSON files for latest image tags and unpinned image
// references in image fields.
func CheckNoLatest(paths []string) ([]string, error) {
	files, err := walkFiles(paths, map[string]bool{".yaml": true, ".yml": true, ".json": true})
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			matches := latestImageLine.FindAllStringSubmatch(line, -1)
			for _, m := range matches {
				val := m[2]
				if val == "latest" || strings.HasSuffix(val, ":latest") {
					errs = append(errs, fmt.Sprintf("%s:%d: latest tag forbidden (%s: %s)", f, i+1, m[1], val))
				}
			}
			for _, m := range quotedLatest.FindAllStringSubmatch(line, -1) {
				val := m[2]
				if val == "latest" || strings.HasSuffix(val, ":latest") {
					errs = append(errs, fmt.Sprintf("%s:%d: latest tag forbidden (%s: %s)", f, i+1, m[1], val))
				}
			}
		}
	}
	return errs, nil
}

// CheckDockerfile asserts the operator Dockerfile keeps a minimal non-root
// final stage, no latest tag and no root user.
func CheckDockerfile(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("read Dockerfile: %v", err)}
	}
	text := string(raw)
	var errs []string
	if strings.Contains(text, ":latest") {
		errs = append(errs, fmt.Sprintf("%s: latest base image tag forbidden", path))
	}
	if !strings.Contains(text, "FROM gcr.io/distroless/") {
		errs = append(errs, fmt.Sprintf("%s: final image must be distroless/minimal", path))
	}
	if !strings.Contains(text, "USER 65532") {
		errs = append(errs, fmt.Sprintf("%s: final image must run as non-root USER 65532", path))
	}
	if regexp.MustCompile(`(?m)^\s*USER\s+(root|0)(:0)?\s*$`).MatchString(text) {
		errs = append(errs, fmt.Sprintf("%s: final image must not run as root", path))
	}
	return errs
}
