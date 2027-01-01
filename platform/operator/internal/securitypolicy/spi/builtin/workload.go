// Package builtin provides the compiled-in SecurityPolicy evaluators:
// pod-security, workload-admission, registry-allowlist and image-provenance.
package builtin

import (
	"fmt"
	"strings"
)

// annotated helpers for reading decoded JSON/YAML workload maps.

func asMap(v interface{}) (map[string]interface{}, bool) {
	m, ok := v.(map[string]interface{})
	return m, ok
}

func asSlice(v interface{}) ([]interface{}, bool) {
	s, ok := v.([]interface{})
	return s, ok
}

func asString(v interface{}) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// workloadKind returns the workload kind (default Pod).
func workloadKind(workload map[string]interface{}) string {
	if k, ok := asString(workload["kind"]); ok && k != "" {
		return k
	}
	if k, ok := asString(workload["apiVersion"]); ok && k == "v1" {
		return "Pod"
	}
	return "Pod"
}

// workloadName returns metadata.name (or "unknown").
func workloadName(workload map[string]interface{}) string {
	if md, ok := asMap(workload["metadata"]); ok {
		if n, ok := asString(md["name"]); ok && n != "" {
			return n
		}
	}
	return "unknown"
}

// podSpec locates the PodSpec inside a workload object.
func podSpec(workload map[string]interface{}) (map[string]interface{}, bool) {
	spec, ok := asMap(workload["spec"])
	if !ok {
		return nil, false
	}
	switch workloadKind(workload) {
	case "Pod":
		return spec, true
	case "CronJob":
		jt, ok := asMap(spec["jobTemplate"])
		if !ok {
			return nil, false
		}
		jts, ok := asMap(jt["spec"])
		if !ok {
			return nil, false
		}
		tmpl, ok := asMap(jts["template"])
		if !ok {
			return nil, false
		}
		return asMap(tmpl["spec"])
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job":
		tmpl, ok := asMap(spec["template"])
		if !ok {
			return nil, false
		}
		return asMap(tmpl["spec"])
	default:
		if _, ok := spec["containers"]; ok {
			return spec, true
		}
		if tmpl, ok := asMap(spec["template"]); ok {
			if ps, ok := asMap(tmpl["spec"]); ok {
				return ps, true
			}
		}
	}
	return nil, false
}

// podMetadata returns the pod-level metadata map (for annotations/labels).
func podMetadata(workload map[string]interface{}) map[string]interface{} {
	spec, _ := asMap(workload["spec"])
	if spec == nil {
		return nil
	}
	if tmpl, ok := asMap(spec["template"]); ok {
		if md, ok := asMap(tmpl["metadata"]); ok {
			return md
		}
	}
	if md, ok := asMap(workload["metadata"]); ok {
		return md
	}
	return nil
}

// workloadContainers returns all containers (containers, initContainers,
// ephemeralContainers) as name + map pairs.
type containerRef struct {
	Name    string
	Image   string
	Raw     map[string]interface{}
	Section string
}

func workloadContainers(workload map[string]interface{}) []containerRef {
	ps, ok := podSpec(workload)
	if !ok {
		return nil
	}
	var out []containerRef
	for _, section := range []string{"containers", "initContainers", "ephemeralContainers"} {
		items, ok := asSlice(ps[section])
		if !ok {
			continue
		}
		for i, item := range items {
			m, ok := asMap(item)
			if !ok {
				continue
			}
			name, _ := asString(m["name"])
			if name == "" {
				name = fmt.Sprintf("%s[%d]", section, i)
			}
			image, _ := asString(m["image"])
			out = append(out, containerRef{Name: name, Image: image, Raw: m, Section: section})
		}
	}
	return out
}

// imageRegistry parses a container image reference into its registry host and
// reports whether the reference carries an explicit registry.
func imageRegistry(image string) (host string, explicit bool) {
	img := strings.TrimSpace(image)
	if img == "" {
		return "", false
	}
	// Strip digest then tag from the last path component.
	if idx := strings.Index(img, "@"); idx >= 0 {
		img = img[:idx]
	}
	parts := strings.SplitN(img, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost") {
		return strings.ToLower(parts[0]), true
	}
	// Strip tag on single-component image.
	first := parts[0]
	if len(parts) == 2 {
		first = parts[0]
	}
	if idx := strings.LastIndex(first, ":"); idx >= 0 && !strings.Contains(first[idx:], "/") {
		// e.g. docker.io:5000 handled above; here no slash registry like "nginx:1"
	}
	return "docker.io", false
}

// matchRegistryHost reports whether host matches pattern. Wildcard form
// "*.domain.com" matches any subdomain of domain.com and domain.com itself.
func matchRegistryHost(pattern, host string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "*.") {
		suffix := p[1:] // ".domain.com"
		if strings.HasSuffix(host, suffix) {
			return true
		}
		return host == p[2:]
	}
	return p == host
}

func workloadAnnotations(req map[string]interface{}, fallback map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range fallback {
		out[k] = v
	}
	md := podMetadata(req)
	if md == nil {
		return out
	}
	if anns, ok := asMap(md["annotations"]); ok {
		for k, v := range anns {
			if s, ok := asString(v); ok {
				out[k] = s
			}
		}
	}
	return out
}
