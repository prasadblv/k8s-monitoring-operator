# Unit Test Instructions — u15-distribution-packager

## Prerequisites
- Go toolchain if packaging tooling is Go-based; bash/sh, jq, tar, sha256sum/shasum, Helm, kubeconform/OLM tooling optionally available.
- Docker/cosign/Syft/Trivy optional for full artifact/signature/image build tests; tests must skip gracefully with explicit notice when optional external tools are absent but still verify fixture-based logic.
- `network-blocked` bundle test uses standard shell + local filesystem/temp dirs; no external network.

## Commands (run from repo root / platform/distribution per Makefile)
1. `make package-test` → runs packaging unit/script tests (`go test ./...` if Go module present; otherwise `bash` test suite under `platform/distribution/test/`), checks SBOM/manifest/signature/bundle/index/license/hardening logic with fixtures.
2. `make package-verify` → verifies generated packaging fixtures: CycloneDX SBOM structure, trusted-signers signature fixture acceptance/rejection, checksum/index completeness, no `latest` tags, hardened securityContext assertions, OLM validation script checks.
3. `make package-test-offline` → network-blocked bundle import and refresh tests (uses local registry/fixture or filesystem; fails if any outbound fetch attempted).
4. `make package-lint` → shell syntax (`bash -n`), YAML lint (`yamllint` where available), workflow lint (`actionlint` where available), `gofmt`/`go vet` if Go code present.
5. Optional external-tool integration (when Docker/cosign/Trivy/OLM tools installed): `make package-build-dryrun` builds multi-arch image/ index (or inspects config), SBOM/signature against fixtures, OLM validate/scorecard; record clearly in results when skipped due missing tooling, never as passed.
