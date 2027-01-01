# platform/distribution — U15 DistributionPackager

Go tooling (`cmd/distctl`, `internal/*`), shell entrypoints (`scripts/`),
integration tests (`test/`) and fixtures (`testdata/`) for reproducible
multi-arch builds, CycloneDX SBOMs, cosign-compatible signatures/provenance,
Contract 28 release manifest composition, OLM validation, license/hardening
gates, CI workflow templates and the air-gapped offline OCI bundle.

## Quick commands (from repository root)

```bash
make package-test            # go test ./... -race + >=80% coverage floor
make package-verify          # fixture end-to-end verification (no network)
make package-test-offline    # network-blocked offline import + refresh tests
make package-lint            # bash -n, gofmt, go vet, YAML/workflow parse
make package-sbom            # generate SBOM from config/build/manifest-refs.yaml
make package-license         # license allowlist / AGPL / exceptions gate
make package-hardening       # securityContext / digest / no-latest assertions
make package-olm             # OLM CSV/bundle validation
make package-build-dryrun    # fixture flow + workflow dry-run + optional external tool notices
make package-workflow-dryrun # executes every ci-release.sh stage with fixtures/stub tools
make package-gates MODE=pr   # pipeline gates (release mode fails closed on missing artifacts)
```

Release-only targets (`package-sign`, `package-release-manifest`,
`package-bundle`, `package-refresh`) require release pipeline environment
inputs and signing keys supplied as CI secret files (never in the repo); see
`docs/release-runbook.md`.

Design and security notes: `docs/distribution-packaging.md`,
`docs/release-runbook.md`, `docs/air-gapped-refresh.md`,
`docs/trust-anchor-key-rotation.md`, `SECURITY.md`.
