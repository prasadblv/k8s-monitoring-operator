// Command distctl implements the distribution packaging toolchain commands
// used by the scripts and CI pipeline.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func parseNow(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("--now must be RFC3339: %w", err)
	}
	return t, nil
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

func writeFile(path string, data []byte) error {
	if dir := dirOf(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "."
	}
	if i == 0 {
		return "/"
	}
	return p[:i]
}

func printJSON(v interface{}) {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println(string(out))
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: distctl <command> [flags]

commands:
  digest path <path>
  sbom generate|validate
  sign artifact|image
  verify signature|checksums
  tag verify|create
  manifest compose|validate
  vulndb validate|fetch
  olm validate
  license check
  hardening check
  nolatest check
  cve check
  docs check
  gates run
  defects collect
  images list
  bundle build|validate|import|refresh
  keygen trust-fixture`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "digest":
		err = cmdDigest(args)
	case "sbom":
		err = cmdSBOM(args)
	case "sign":
		err = cmdSign(args)
	case "verify":
		err = cmdVerify(args)
	case "tag":
		err = cmdTag(args)
	case "manifest":
		err = cmdManifest(args)
	case "vulndb":
		err = cmdVulnDB(args)
	case "olm":
		err = cmdOLM(args)
	case "license":
		err = cmdLicense(args)
	case "hardening":
		err = cmdHardening(args)
	case "nolatest":
		err = cmdNoLatest(args)
	case "cve":
		err = cmdCVE(args)
	case "docs":
		err = cmdDocs(args)
	case "gates":
		err = cmdGates(args)
	case "defects":
		err = cmdDefects(args)
	case "images":
		err = cmdImages(args)
	case "bundle":
		err = cmdBundle(args)
	case "keygen":
		err = cmdKeygen(args)
	case "build-multiarch":
		err = cmdBuildMultiarch(args)
	case "fixture":
		err = cmdFixture(args)
	case "image-scan":
		err = cmdImageScan(args)
	case "secret-scan":
		err = cmdSecretScan(args)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type imageBuildInfo struct {
	Platforms   map[string]string `json:"platforms"`
	IndexDigest string            `json:"indexDigest"`
	Repository  string            `json:"repository"`
	Version     string            `json:"version"`
	Commit      string            `json:"commit"`
	Tag         string            `json:"tag"`
}

func readImageBuild(path string) (imageBuildInfo, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return imageBuildInfo{}, err
	}
	var img imageBuildInfo
	if err := json.Unmarshal(raw, &img); err != nil {
		return imageBuildInfo{}, err
	}
	return img, nil
}
