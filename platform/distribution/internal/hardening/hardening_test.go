package hardening_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"monitoring.platform.io/distribution/internal/hardening"
	"monitoring.platform.io/distribution/internal/testsupport"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestRepoManifestsHardened(t *testing.T) {
	root := repoRoot(t)
	for _, p := range []string{
		filepath.Join(root, "config", "manager", "manager.yaml"),
		filepath.Join(root, "config", "olm", "csv.yaml"),
	} {
		if errs := hardening.ValidateManifestFile(p); len(errs) > 0 {
			t.Fatalf("%s hardening violations: %v", p, errs)
		}
	}
	if errs := hardening.ValidateHelmChart(filepath.Join(root, "config", "helm", "operator-core")); len(errs) > 0 {
		t.Fatalf("helm chart hardening violations: %v", errs)
	}
	if errs := hardening.CheckDockerfile(filepath.Join(root, "platform", "operator", "Dockerfile")); len(errs) > 0 {
		t.Fatalf("Dockerfile hardening violations: %v", errs)
	}
	if errs, err := hardening.CheckNoLatest([]string{filepath.Join(root, "config")}); err != nil || len(errs) > 0 {
		t.Fatalf("repo config has latest tags: %v, %v", errs, err)
	}
}

func TestValidatePodSpecRejectsViolations(t *testing.T) {
	good := func() map[string]interface{} {
		return map[string]interface{}{
			"securityContext": map[string]interface{}{
				"runAsNonRoot": true, "runAsUser": 65532,
				"seccompProfile": map[string]interface{}{"type": "RuntimeDefault"},
			},
			"containers": []interface{}{
				map[string]interface{}{
					"name":  "manager",
					"image": "registry.local/platform/operator-core@sha256:" + strings.Repeat("a", 64),
					"securityContext": map[string]interface{}{
						"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "runAsNonRoot": true,
						"seccompProfile":  map[string]interface{}{"type": "RuntimeDefault"},
						"appArmorProfile": map[string]interface{}{"type": "RuntimeDefault"},
						"capabilities":    map[string]interface{}{"drop": []interface{}{"ALL"}},
					},
				},
			},
		}
	}
	if errs := hardening.ValidatePodSpec(good(), "good"); len(errs) != 0 {
		t.Fatalf("good pod rejected: %v", errs)
	}
	cases := map[string]func(map[string]interface{}){
		"nil pod":                     nil,
		"hostNetwork":                 func(p map[string]interface{}) { p["hostNetwork"] = true },
		"hostPID":                     func(p map[string]interface{}) { p["hostPID"] = true },
		"hostIPC":                     func(p map[string]interface{}) { p["hostIPC"] = true },
		"missing pod securityContext": func(p map[string]interface{}) { delete(p, "securityContext") },
		"pod runAsNonRoot false":      func(p map[string]interface{}) { p["securityContext"].(map[string]interface{})["runAsNonRoot"] = false },
		"pod seccomp unset": func(p map[string]interface{}) {
			p["securityContext"].(map[string]interface{})["seccompProfile"] = map[string]interface{}{"type": "Unconfined"}
		},
		"pod runAsUser root": func(p map[string]interface{}) { p["securityContext"].(map[string]interface{})["runAsUser"] = 0 },
		"no containers":      func(p map[string]interface{}) { p["containers"] = []interface{}{} },
		"container missing name": func(p map[string]interface{}) {
			c := p["containers"].([]interface{})[0].(map[string]interface{})
			delete(c, "name")
		},
		"container missing image": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["image"] = ""
		},
		"image unpinned": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["image"] = "nginx:1.0"
		},
		"image bad digest": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["image"] = "repo@sha256:xyz"
		},
		"image latest": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["image"] = "repo:latest@sha256:" + strings.Repeat("a", 64)
		},
		"missing container securityContext": func(p map[string]interface{}) {
			delete(p["containers"].([]interface{})[0].(map[string]interface{}), "securityContext")
		},
		"allowPrivilegeEscalation true": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["allowPrivilegeEscalation"] = true
		},
		"readOnlyRootFilesystem false": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["readOnlyRootFilesystem"] = false
		},
		"runAsNonRoot false": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["runAsNonRoot"] = false
		},
		"privileged true": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["privileged"] = true
		},
		"missing seccomp": func(p map[string]interface{}) {
			delete(p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{}), "seccompProfile")
		},
		"missing appArmor": func(p map[string]interface{}) {
			delete(p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{}), "appArmorProfile")
		},
		"caps not ALL": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["capabilities"] = map[string]interface{}{"drop": []interface{}{"NET_RAW"}}
		},
		"runAsUser root": func(p map[string]interface{}) {
			p["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})["runAsUser"] = 0
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := good()
			if mutate == nil {
				p = nil
			} else {
				mutate(p)
			}
			if errs := hardening.ValidatePodSpec(p, "test"); len(errs) == 0 {
				t.Fatalf("expected violation for %s", name)
			}
		})
	}
	// initContainers violations detected.
	p := good()
	p["initContainers"] = []interface{}{map[string]interface{}{"name": "init", "image": "nginx"}}
	if errs := hardening.ValidatePodSpec(p, "init"); len(errs) == 0 {
		t.Fatal("initContainer violation not detected")
	}
}

func TestHelmChartViolations(t *testing.T) {
	root := repoRoot(t)
	chart := filepath.Join(root, "config", "helm", "operator-core")
	dest := filepath.Join(t.TempDir(), "chart")
	if err := os.CopyFS(dest, os.DirFS(chart)); err != nil {
		t.Fatal(err)
	}
	if errs := hardening.ValidateHelmChart(dest); len(errs) > 0 {
		t.Fatalf("copied chart should pass: %v", errs)
	}
	values := filepath.Join(dest, "values.yaml")
	raw, _ := os.ReadFile(values)
	testsupport.WriteFile(t, values, []byte(strings.Replace(string(raw), "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "latest", 1)))
	if errs := hardening.ValidateHelmChart(dest); len(errs) == 0 {
		t.Fatal("latest chart digest should fail")
	}
	testsupport.WriteFile(t, values, raw)
	tpl := filepath.Join(dest, "templates", "deployment.yaml")
	rawTpl, _ := os.ReadFile(tpl)
	testsupport.WriteFile(t, tpl, []byte(strings.Replace(string(rawTpl), "readOnlyRootFilesystem: true", "readOnlyRootFilesystem: false", 1)))
	if errs := hardening.ValidateHelmChart(dest); len(errs) == 0 {
		t.Fatal("missing readOnlyRootFilesystem should fail")
	}
	_ = os.Remove(tpl)
	if errs := hardening.ValidateHelmChart(dest); len(errs) == 0 {
		t.Fatal("missing template should fail")
	}
	if errs := hardening.ValidateHelmChart(t.TempDir()); len(errs) == 0 {
		t.Fatal("missing chart dir should fail")
	}
}

func TestNoLatestAndDockerfile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yaml")
	testsupport.WriteFile(t, good, []byte("image: registry.local/x@sha256:"+strings.Repeat("a", 64)+"\n"))
	if errs, err := hardening.CheckNoLatest([]string{good}); err != nil || len(errs) != 0 {
		t.Fatalf("good file failed: %v %v", errs, err)
	}
	for name, content := range map[string]string{
		"latest yaml":      "image: nginx:latest\n",
		"latest container": "containerImage: repo/app:latest\n",
		"latest json":      `{"image":"repo/app:latest"}`,
		"latest tag":       "tag: latest\n",
	} {
		p := filepath.Join(dir, name+".yaml")
		testsupport.WriteFile(t, p, []byte(content))
		if errs, err := hardening.CheckNoLatest([]string{p}); err != nil || len(errs) == 0 {
			t.Fatalf("case %s expected latest violation: %v %v", name, errs, err)
		}
	}
	if _, err := hardening.CheckNoLatest([]string{filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("missing path should fail")
	}
	// Dockerfile checks.
	df := filepath.Join(dir, "Dockerfile")
	testsupport.WriteFile(t, df, []byte("FROM golang:1.26 AS builder\nFROM gcr.io/distroless/static-debian12:nonroot\nUSER 65532:65532\n"))
	if errs := hardening.CheckDockerfile(df); len(errs) != 0 {
		t.Fatalf("good Dockerfile failed: %v", errs)
	}
	for name, content := range map[string]string{
		"latest base":    "FROM golang:latest\nFROM gcr.io/distroless/static:nonroot\nUSER 65532:65532\n",
		"root user":      "FROM gcr.io/distroless/static:nonroot\nUSER root\n",
		"non distroless": "FROM alpine:3.20\nUSER 65532:65532\n",
	} {
		p := filepath.Join(dir, name+".Dockerfile")
		testsupport.WriteFile(t, p, []byte(content))
		if errs := hardening.CheckDockerfile(p); len(errs) == 0 {
			t.Fatalf("case %s expected Dockerfile violation", name)
		}
	}
	if errs := hardening.CheckDockerfile(filepath.Join(dir, "missing")); len(errs) == 0 {
		t.Fatal("missing Dockerfile should fail")
	}
}
