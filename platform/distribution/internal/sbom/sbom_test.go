package sbom_test

import (
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/testsupport"
)

const (
	indexDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	amdDigest   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	armDigest   = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	chartDigest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

func baseOpts(t *testing.T) sbom.GenerateOptions {
	t.Helper()
	return sbom.GenerateOptions{
		Version: "0.1.0-alpha.1", Commit: "0123456789abcdef0123456789abcdef01234567",
		Repository: "registry.local/platform/operator-core", IndexDigest: indexDigest,
		Platforms: map[string]string{"linux/amd64": amdDigest, "linux/arm64": armDigest},
		ChartName: "operator-core", ChartVersion: "0.1.0-alpha.1", ChartDigest: chartDigest,
		Manifests: map[string]string{"crd": chartDigest, "rbac": chartDigest, "webhook": chartDigest},
		Timestamp: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestGenerateAndValidateHappyPath(t *testing.T) {
	gomod := t.TempDir() + "/go.mod"
	testsupport.WriteFile(t, gomod, []byte(`module example.test/op

go 1.26.0

require (
	github.com/go-logr/logr v1.4.3
	sigs.k8s.io/yaml v1.6.0 // indirect
)

require example.test/single v1.0.0
`))
	opts := baseOpts(t)
	opts.GoModPath = gomod
	opts.DepLicenses = map[string]string{"github.com/go-logr/logr": "Apache-2.0", "sigs.k8s.io/yaml": "Apache-2.0", "example.test/single": "MIT"}
	bom, err := sbom.Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := sbom.Validate(bom, &sbom.Expectation{
		Repository: opts.Repository, IndexDigest: indexDigest, Version: opts.Version,
		RequireKinds: []string{"helm-chart", "kubernetes-manifests"},
	}); err != nil {
		t.Fatalf("validate failed: %v", err)
	}
	if bom.BOMFormat != "CycloneDX" || bom.SpecVersion != "1.5" || !strings.HasPrefix(bom.SerialNumber, "urn:uuid:") {
		t.Fatalf("unexpected bom header: %+v", bom)
	}
	libCount := 0
	for _, c := range bom.Components {
		if c.Type == "library" {
			libCount++
		}
	}
	if libCount != 3 {
		t.Fatalf("expected 3 library components, got %d", libCount)
	}
	data, err := sbom.Marshal(bom)
	if err != nil || len(data) == 0 {
		t.Fatalf("marshal: %v", err)
	}
	parsed, err := sbom.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir() + "/sbom.json"
	testsupport.WriteFile(t, tmp, data)
	if _, err := sbom.ValidateFile(tmp, nil); err != nil {
		t.Fatalf("ValidateFile failed: %v", err)
	}
	if _, err := sbom.ValidateFile(t.TempDir()+"/missing.json", nil); err == nil {
		t.Fatal("missing sbom should fail")
	}
	_ = parsed
}

func TestGenerateRejectsMissingInputs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*sbom.GenerateOptions)
	}{
		{"missing version", func(o *sbom.GenerateOptions) { o.Version = "" }},
		{"missing repository", func(o *sbom.GenerateOptions) { o.Repository = "" }},
		{"bad index digest", func(o *sbom.GenerateOptions) { o.IndexDigest = "md5:x" }},
		{"missing amd platform", func(o *sbom.GenerateOptions) { delete(o.Platforms, "linux/amd64") }},
		{"missing arm platform", func(o *sbom.GenerateOptions) { delete(o.Platforms, "linux/arm64") }},
		{"bad platform digest", func(o *sbom.GenerateOptions) { o.Platforms["linux/amd64"] = "nope" }},
		{"missing chart", func(o *sbom.GenerateOptions) { o.ChartName = "" }},
		{"bad chart digest", func(o *sbom.GenerateOptions) { o.ChartDigest = "bad" }},
		{"bad manifest digest", func(o *sbom.GenerateOptions) { o.Manifests["rbac"] = "bad" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseOpts(t)
			tc.mutate(&opts)
			if _, err := sbom.Generate(opts); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
	opts := baseOpts(t)
	opts.GoModPath = "/nonexistent/go.mod"
	if _, err := sbom.Generate(opts); err == nil {
		t.Fatal("missing go.mod should fail")
	}
}

func TestValidateRejectsMalformedBOMs(t *testing.T) {
	opts := baseOpts(t)
	base, err := sbom.Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sbom.Parse([]byte("{")); err == nil {
		t.Fatal("invalid JSON should fail")
	}
	cases := []struct {
		name   string
		mutate func(*sbom.BOM)
		exp    *sbom.Expectation
	}{
		{"wrong bomFormat", func(b *sbom.BOM) { b.BOMFormat = "SPDX" }, nil},
		{"wrong specVersion", func(b *sbom.BOM) { b.SpecVersion = "9.9" }, nil},
		{"zero version", func(b *sbom.BOM) { b.Version = 0 }, nil},
		{"bad timestamp", func(b *sbom.BOM) { b.Metadata.Timestamp = "today" }, nil},
		{"no tools", func(b *sbom.BOM) { b.Metadata.Tools = nil }, nil},
		{"missing component version", func(b *sbom.BOM) { b.Metadata.Component.Version = "" }, nil},
		{"missing component hash", func(b *sbom.BOM) { b.Metadata.Component.Hashes = nil }, nil},
		{"hash mismatch", func(b *sbom.BOM) { b.Metadata.Component.Hashes[0].Content = strings.Repeat("0", 64) }, nil},
		{"missing index digest", func(b *sbom.BOM) { b.Metadata.Component.Properties[1].Value = "" }, nil},
		{"missing platform digest", func(b *sbom.BOM) {
			var props []sbom.Property
			for _, p := range b.Metadata.Component.Properties {
				if p.Name == "oci:platformDigest:linux/arm64" {
					continue
				}
				props = append(props, p)
			}
			b.Metadata.Component.Properties = props
		}, nil},
		{"bad platform digest", func(b *sbom.BOM) {
			for i := range b.Metadata.Component.Properties {
				if b.Metadata.Component.Properties[i].Name == "oci:platformDigest:linux/arm64" {
					b.Metadata.Component.Properties[i].Value = "bad"
				}
			}
		}, nil},
		{"no components", func(b *sbom.BOM) { b.Components = nil }, nil},
		{"duplicate bom-ref", func(b *sbom.BOM) { b.Components = append(b.Components, b.Components[0]) }, nil},
		{"empty license", func(b *sbom.BOM) { b.Components[0].Licenses = []sbom.LicenseChoice{{}} }, nil},
		{"bad component hash", func(b *sbom.BOM) { b.Components[0].Hashes = []sbom.Hash{{Alg: "MD5", Content: "x"}} }, nil},
		{"expected digest mismatch", func(b *sbom.BOM) {}, &sbom.Expectation{IndexDigest: "sha256:" + strings.Repeat("1", 64)}},
		{"expected version mismatch", func(b *sbom.BOM) {}, &sbom.Expectation{Version: "9.9.9"}},
		{"expected repository mismatch", func(b *sbom.BOM) {}, &sbom.Expectation{Repository: "registry.local/other"}},
		{"missing required kind", func(b *sbom.BOM) {}, &sbom.Expectation{RequireKinds: []string{"unknown-kind"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bom := base
			// Deep-ish copy for slices mutated in place.
			bom.Metadata.Component.Hashes = append([]sbom.Hash(nil), base.Metadata.Component.Hashes...)
			bom.Metadata.Component.Properties = append([]sbom.Property(nil), base.Metadata.Component.Properties...)
			bom.Components = append([]sbom.Component(nil), base.Components...)
			for i := range bom.Components {
				bom.Components[i].Hashes = append([]sbom.Hash(nil), base.Components[i].Hashes...)
				bom.Components[i].Licenses = append([]sbom.LicenseChoice(nil), base.Components[i].Licenses...)
				bom.Components[i].Properties = append([]sbom.Property(nil), base.Components[i].Properties...)
			}
			tc.mutate(&bom)
			if err := sbom.Validate(bom, tc.exp); err == nil {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
		})
	}
}
