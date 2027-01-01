// Package license implements the license compatibility gate: permissive
// allowlist, AGPL boundary for the operator image/binary, and exception
// records that require justification, owner and a future expiry date.
package license

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/sbom"
)

// Allowlist is release-policy/license-allowlist.yaml.
type Allowlist struct {
	Allowed        []string `yaml:"allowed"`
	Denied         []string `yaml:"denied"`
	AGPLComponents []string `yaml:"agplComponents"`
}

// Exception is one checked-in license exception.
type Exception struct {
	ID            string `yaml:"id"`
	Component     string `yaml:"component"`
	License       string `yaml:"license"`
	Justification string `yaml:"justification"`
	Owner         string `yaml:"owner"`
	Expiry        string `yaml:"expiry"`
}

// ExceptionsFile is the config/license-exceptions.yaml document.
type ExceptionsFile struct {
	Exceptions []Exception `yaml:"exceptions"`
}

// DependencyLicenses maps Go module paths to SPDX identifiers.
type DependencyLicenses struct {
	Modules map[string]string `yaml:"modules"`
}

// ImageContents is an optional serialised image content inventory.
type ImageContents struct {
	Entries []struct {
		Name    string `json:"name"`
		License string `json:"license"`
	} `json:"entries"`
}

// Finding is one license gate violation.
type Finding struct {
	Source    string `json:"source"`
	Component string `json:"component,omitempty"`
	License   string `json:"license,omitempty"`
	Message   string `json:"message"`
	Blocking  bool   `json:"blocking"`
}

// Report is the gate result.
type Report struct {
	Findings          []Finding `json:"findings"`
	ExceptionsApplied []string  `json:"exceptionsApplied"`
	CheckedComponents int       `json:"checkedComponents"`
	CheckedModules    int       `json:"checkedModules"`
}

// Blocking returns only blocking findings.
func (r Report) Blocking() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Blocking {
			out = append(out, f)
		}
	}
	return out
}

// LoadAllowlist reads the allowlist YAML.
func LoadAllowlist(path string) (Allowlist, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Allowlist{}, fmt.Errorf("read license allowlist: %w", err)
	}
	var a Allowlist
	if err := yaml.Unmarshal(raw, &a); err != nil {
		return Allowlist{}, fmt.Errorf("parse license allowlist: %w", err)
	}
	if len(a.Allowed) == 0 || len(a.Denied) == 0 {
		return Allowlist{}, fmt.Errorf("license allowlist requires non-empty allowed and denied lists")
	}
	return a, nil
}

// LoadExceptions reads one or more exception files. Missing files are allowed
// only when required is false.
func LoadExceptions(paths []string, required bool) ([]Exception, error) {
	var out []Exception
	for _, p := range paths {
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				if required {
					return nil, fmt.Errorf("license exceptions file %s missing", p)
				}
				continue
			}
			return nil, fmt.Errorf("read license exceptions: %w", err)
		}
		var ef ExceptionsFile
		if err := yaml.Unmarshal(raw, &ef); err != nil {
			return nil, fmt.Errorf("parse license exceptions: %w", err)
		}
		out = append(out, ef.Exceptions...)
	}
	return out, nil
}

// LoadDependencyLicenses reads dependency-licenses.yaml.
func LoadDependencyLicenses(path string) (DependencyLicenses, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DependencyLicenses{}, fmt.Errorf("read dependency licenses: %w", err)
	}
	var d DependencyLicenses
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return DependencyLicenses{}, fmt.Errorf("parse dependency licenses: %w", err)
	}
	if len(d.Modules) == 0 {
		return DependencyLicenses{}, fmt.Errorf("dependency licenses map is empty")
	}
	return d, nil
}

// Options configures the license gate.
type Options struct {
	RepoRoot               string
	SBOMPaths              []string
	ImageContentsPath      string
	GoModPath              string
	DependencyLicensesPath string
	AllowlistPath          string
	ExceptionsPaths        []string
	Now                    time.Time
}

type exceptionKey struct {
	component string
	license   string
}

type exceptionSet struct {
	valid map[exceptionKey]Exception
	errs  []Finding
}

func parseExpiry(s string) (time.Time, error) {
	return time.Parse("2006-01-02", strings.TrimSpace(s))
}

func buildExceptionSet(exs []Exception, now time.Time) exceptionSet {
	set := exceptionSet{valid: map[exceptionKey]Exception{}}
	seenID := map[string]bool{}
	for i, ex := range exs {
		label := ex.ID
		if label == "" {
			label = fmt.Sprintf("exception[%d]", i)
		}
		bad := func(msg string) {
			set.errs = append(set.errs, Finding{Source: "license-exceptions", Component: label, Message: msg, Blocking: true})
		}
		if ex.ID == "" {
			bad("exception id is required")
			continue
		}
		if seenID[ex.ID] {
			bad("duplicate exception id")
			continue
		}
		seenID[ex.ID] = true
		if ex.Component == "" && ex.License == "" {
			bad("exception must name a component or license")
			continue
		}
		if strings.TrimSpace(ex.Justification) == "" {
			bad("exception justification is required")
			continue
		}
		if strings.TrimSpace(ex.Owner) == "" {
			bad("exception owner is required")
			continue
		}
		if strings.TrimSpace(ex.Expiry) == "" {
			bad("exception expiry is required")
			continue
		}
		exp, err := parseExpiry(ex.Expiry)
		if err != nil {
			bad(fmt.Sprintf("exception expiry %q must be YYYY-MM-DD", ex.Expiry))
			continue
		}
		// Expiry is inclusive through the end of that UTC day.
		if now.UTC().After(exp.Add(24*time.Hour - time.Second)) {
			set.errs = append(set.errs, Finding{Source: "license-exceptions", Component: ex.Component, License: ex.License, Message: fmt.Sprintf("exception %s expired on %s", ex.ID, ex.Expiry), Blocking: true})
			continue
		}
		set.valid[exceptionKey{ex.Component, ex.License}] = ex
	}
	return set
}

func (s exceptionSet) lookup(component, lic string) (Exception, bool) {
	for k, ex := range s.valid {
		// exact component+license or component-only / license-only
		if (k.component == "" || k.component == component) && (k.license == "" || k.license == lic) {
			return ex, true
		}
	}
	return Exception{}, false
}

// Check evaluates the license gate and returns findings.
func Check(opts Options) (Report, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	allow, err := LoadAllowlist(opts.AllowlistPath)
	if err != nil {
		return Report{}, err
	}
	allowed := map[string]bool{}
	denied := map[string]bool{}
	for _, l := range allow.Allowed {
		allowed[l] = true
	}
	for _, l := range allow.Denied {
		denied[l] = true
	}
	agplNames := allow.AGPLComponents
	exs, err := LoadExceptions(opts.ExceptionsPaths, false)
	if err != nil {
		return Report{}, err
	}
	exSet := buildExceptionSet(exs, now)
	rep := Report{}
	rep.Findings = append(rep.Findings, exSet.errs...)
	add := func(f Finding) { rep.Findings = append(rep.Findings, f) }

	isDeniedLicense := func(lic string) bool {
		u := strings.ToUpper(lic)
		if denied[lic] {
			return true
		}
		for d := range denied {
			if strings.EqualFold(d, lic) {
				return true
			}
		}
		for _, bad := range []string{"AGPL", "GPL", "SSPL", "BUSL", "ELASTIC"} {
			if strings.Contains(u, bad) {
				return true
			}
		}
		return false
	}
	isAGPLComponent := func(name string) bool {
		lower := strings.ToLower(name)
		for _, c := range agplNames {
			if c != "" && strings.Contains(lower, strings.ToLower(c)) {
				return true
			}
		}
		return false
	}
	checkLicenseFinding := func(source, component, lic string, exceptionAllowed bool) {
		rep.CheckedComponents++
		if isAGPLComponent(component) {
			add(Finding{Source: source, Component: component, License: lic, Blocking: true,
				Message: fmt.Sprintf("AGPL component %q must never be packaged into the operator image/binary (deploy separately)", component)})
			return
		}
		if lic == "" || strings.EqualFold(lic, "NOASSERTION") {
			add(Finding{Source: source, Component: component, License: lic, Blocking: true,
				Message: fmt.Sprintf("component %q has no declared license (fail-closed)", component)})
			return
		}
		if isDeniedLicense(lic) {
			add(Finding{Source: source, Component: component, License: lic, Blocking: true,
				Message: fmt.Sprintf("component %q uses disallowed license %q (not exceptionable)", component, lic)})
			return
		}
		if allowed[lic] {
			return
		}
		if exceptionAllowed {
			if ex, ok := exSet.lookup(component, lic); ok {
				rep.ExceptionsApplied = append(rep.ExceptionsApplied, fmt.Sprintf("%s (%s/%s) until %s owner %s", ex.ID, component, lic, ex.Expiry, ex.Owner))
				return
			}
		}
		add(Finding{Source: source, Component: component, License: lic, Blocking: true,
			Message: fmt.Sprintf("component %q license %q is not on the permissive allowlist", component, lic)})
	}

	// License declarations of the operator/CLI/chart/Contract 28 manifest.
	if opts.RepoRoot != "" {
		readme := strings.Join([]string{opts.RepoRoot, "docs", "README.md"}, string(os.PathSeparator))
		if raw, err := os.ReadFile(readme); err != nil {
			add(Finding{Source: "declarations", Message: fmt.Sprintf("operator license declaration docs/README.md missing: %v", err), Blocking: true})
		} else if !strings.Contains(string(raw), "Apache-2.0") {
			add(Finding{Source: "declarations", Message: "docs/README.md must declare Apache-2.0", Blocking: true})
		}
		chart := filepathJoin(opts.RepoRoot, "config", "helm", "operator-core", "Chart.yaml")
		if raw, err := os.ReadFile(chart); err == nil {
			if !strings.Contains(string(raw), "Apache-2.0") {
				add(Finding{Source: "declarations", Message: "Helm Chart.yaml must declare Apache-2.0", Blocking: true})
			}
		} else {
			add(Finding{Source: "declarations", Message: fmt.Sprintf("Helm Chart.yaml missing: %v", err), Blocking: true})
		}
		manifestRefs := filepathJoin(opts.RepoRoot, "config", "build", "manifest-refs.yaml")
		if raw, err := os.ReadFile(manifestRefs); err == nil {
			if !strings.Contains(string(raw), "Apache-2.0") {
				add(Finding{Source: "declarations", Message: "config/build/manifest-refs.yaml must declare Apache-2.0", Blocking: true})
			}
		} else {
			add(Finding{Source: "declarations", Message: fmt.Sprintf("config/build/manifest-refs.yaml missing: %v", err), Blocking: true})
		}
	}

	// Go module dependency licenses.
	if opts.GoModPath != "" {
		mods, err := sbom.ParseGoMod(opts.GoModPath)
		if err != nil {
			return Report{}, err
		}
		if opts.DependencyLicensesPath == "" {
			return Report{}, fmt.Errorf("dependency licenses mapping is required when a go.mod is scanned")
		}
		depLics, err := LoadDependencyLicenses(opts.DependencyLicensesPath)
		if err != nil {
			return Report{}, err
		}
		for _, m := range mods {
			rep.CheckedModules++
			lic := depLics.Modules[m.Path]
			checkLicenseFinding("go.mod", m.Path, lic, true)
		}
	}

	// SBOM components (operator image scope).
	for _, sbomPath := range opts.SBOMPaths {
		raw, err := os.ReadFile(sbomPath)
		if err != nil {
			return Report{}, fmt.Errorf("read sbom: %w", err)
		}
		bom, err := sbom.Parse(raw)
		if err != nil {
			return Report{}, err
		}
		if err := sbom.Validate(bom, nil); err != nil {
			add(Finding{Source: sbomPath, Message: fmt.Sprintf("invalid sbom: %v", err), Blocking: true})
			continue
		}
		checkLicenses := func(c sbom.Component) {
			if len(c.Licenses) == 0 {
				checkLicenseFinding(sbomPath, c.Name, "", true)
				return
			}
			for _, lc := range c.Licenses {
				lic := lc.Expression
				if lc.License != nil {
					lic = lc.License.ID
					if lic == "" {
						lic = lc.License.Name
					}
				}
				checkLicenseFinding(sbomPath, c.Name, lic, true)
			}
		}
		checkLicenses(bom.Metadata.Component)
		for _, c := range bom.Components {
			checkLicenses(c)
		}
	}

	// Optional serialised image content inventory.
	if opts.ImageContentsPath != "" {
		raw, err := os.ReadFile(opts.ImageContentsPath)
		if err != nil {
			return Report{}, fmt.Errorf("read image contents: %w", err)
		}
		var ic ImageContents
		if err := json.Unmarshal(raw, &ic); err != nil {
			return Report{}, fmt.Errorf("parse image contents: %w", err)
		}
		for _, e := range ic.Entries {
			checkLicenseFinding("image-contents", e.Name, e.License, true)
		}
	}
	return rep, nil
}

func filepathJoin(root string, parts ...string) string {
	all := append([]string{root}, parts...)
	return strings.Join(all, string(os.PathSeparator))
}
