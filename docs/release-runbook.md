# Release runbook

This runbook covers the packaged distribution release for the operator (U15):
signed semver tags, reproducible multi-arch builds, SBOM/signature/provenance,
Contract 28 release manifest composition, release gates, publishing, bundle
assembly and post-release verification.

## Preconditions

### Mandatory release-runner tooling

All release jobs run on a self-hosted GitLab CE runner or Gitea Actions
runner; no cloud-managed service is required. The release pipeline fails
rather than skipping when a required tool is missing, so each runner image / host
must provide:

- `go` (the toolchain pinned by the module), `make`, `bash`, `git`, `tar`,
  `jq`, and `sha256sum` (or macOS `shasum`). `jq` is also used by the publish,
  bundle and defect-ledger steps.
- Docker with the `buildx` plugin for the `build` stage
  (`scripts/build-multiarch.sh` runs `docker buildx build` for
  `linux/amd64,linux/arm64` and fails if `docker` is unavailable; `--dry-run`
  is only for fixture tests, never the release pipeline).
- `skopeo` (preferred) or Docker to mirror every other digest-pinned
  release-scope image from `config/build/bundle-images.yaml` into
  `build/images/<name>.tar`.
- **A container scanner — `trivy` or `grype` is mandatory** on the scan job
  runner. `scripts/ci-release.sh scan` calls `image-scan.sh --require-scanner`;
  a missing scanner fails the job (it is never reported as a passed scan).
  `cosign` and `syft` are not required: SBOM generation and signing are done
  by `distctl` against the trust anchor.
- `skopeo`, `helm` and `oras` on the publish job runner. `scripts/publish.sh`
  pushes the operator image index and release-scope images with `skopeo`
  (verifying each pushed digest with `skopeo inspect`), the Helm chart OCI
  artifact with `helm push`, and SBOM/signature/provenance/checksums/manifests/
  OLM artifacts with `oras push`. Missing tools fail the step.
- `operator-sdk` on the gates job runner. `scripts/ci-release.sh gates` runs
  `olm-validate.sh --scorecard --require-scorecard`, so a missing `operator-sdk`
  fails the release gate. `operator-sdk scorecard` executes the staged bundle
  in a Kubernetes cluster, so the gates runner also needs a reachable cluster
  and a working kubeconfig (`KUBECONFIG` or the runner user's
  `~/.kube/config`, pointing at a Kind/staging cluster) with permission to
  create the scorecard test resources; without it scorecard fails and blocks
  the release.
- `curl` and `jq` on the post-release runner when the defect ledger is
  collected from the tracker API (`scripts/collect-defects.sh` fails closed
  without them); an offline `--from-json` export is the alternative.

Optional/local-only tools (`cosign`, `syft`, `yamllint`, `actionlint`, and a
local `operator-sdk` without a cluster for fixture dry-runs) may be absent on
developer machines; `make package-build-dryrun` reports an explicit NOTICE
when they are skipped and never counts a skip as passed. They do not replace
the mandatory release-runner tools above.

### Registry authentication

`scripts/build-multiarch.sh` (image mirroring), `scripts/publish.sh` and the
scheduled refresh bundle signing steps do not perform an interactive registry
login; the runner must have pre-provisioned credentials for the internal
registry:

- Provide a Docker/OCI registry `config.json` with an `auths` entry for the
  internal registry via `DOCKER_CONFIG` (a directory containing `config.json`)
  or the runner user's default `~/.docker/config.json`. `helm push` and
  `oras push` read the same Docker config; `skopeo` uses `REGISTRY_AUTH_FILE`
  when set, otherwise the same Docker config.
- In CI, materialise the config from the protected CI secret
  (`secrets.REGISTRY_DOCKER_CONFIG` on Gitea Actions or a file-type CI/CD
  variable named `DOCKER_CONFIG`/`REGISTRY_AUTH_FILE` on GitLab) or use a
  pre-authenticated runner service account; the workflow templates never embed
  registry credentials. Credentials need read access to mirror release-scope
  images and read/write access only to the digest-addressed release
  repositories.
- The published operator image index is verified with `skopeo inspect` to
  resolve to the exact index digest; a mismatch fails the publish step.

### Signing keys, mirrors, tags and defects

- Signing private keys exist only in the CI secret store / KMS / Vault or an
  offline key store. They are never committed. The public keys/fingerprints are
  pinned in `release-policy/trusted-signers.yaml`.
- The artifact signing key is supplied as the CI secret
  `RELEASE_ARTIFACT_SIGNING_KEY_FILE` (a path to, or file-type variable
  containing, the ed25519 private key); `RELEASE_SIGNING_KEY_ID` must match a
  non-revoked `artifact-signing` entry in `release-policy/trusted-signers.yaml`.
- The vuln-db job needs the offline vulnerability-DB mirror on its runner at
  `vars.VULN_DB_MIRROR` (default `/srv/offline-mirrors/vuln-db`); a missing
  mirror directory fails closed.
- Defect collection from the tracker API needs `vars.DEFECT_TRACKER_API`,
  `secrets.DEFECT_TRACKER_TOKEN` and the repository path
  (`GITHUB_REPOSITORY`/`CI_PROJECT_PATH`); otherwise pass an offline defect
  export. The collector pages through every tracker page and fails closed if
  pagination cannot complete.
- Release manager is authorised to create `v*` tags; tag protection rules
  allow only the release pipeline/release manager to create or update tags.

## 1. Signed semver tag

Tags must be annotated and signed with the tag-signing key:

```bash
# Create a signed annotated tag vMAJOR.MINOR.PATCH (pre-release suffix allowed, e.g. v0.1.0-alpha.1)
platform/distribution/bin/distctl tag create \
  --repo . --tag v0.1.0-alpha.1 --commit HEAD \
  --key-file "$RELEASE_TAG_SIGNING_KEY_FILE" --key-id release-tag-2026 \
  --message "Release 0.1.0-alpha.1"
```

Verify before building (the release pipeline runs this first and fails closed):

```bash
bash platform/distribution/scripts/tag-verify.sh \
  --repo . --tag v0.1.0-alpha.1 \
  --trust-anchor release-policy/trusted-signers.yaml
```

Rejected: lightweight tags, unsigned annotated tags, non-semver tag names,
tags signed by an unknown/revoked key or by an artifact key, mismatched tag
name/commit, or tags pointing at non-commit objects. Contract 28 `version` is
the tag without the leading `v` (`v0.1.0-alpha.1` → `0.1.0-alpha.1`).

## 2. Build multi-arch images (linux/amd64 + linux/arm64)

```bash
bash platform/distribution/scripts/build-multiarch.sh --repo-root . --version 0.1.0-alpha.1 --commit <sha> --dry-run
```

- Real builds use `docker buildx` for `linux/amd64,linux/arm64` with
  `-trimpath`, committed lockfiles and pinned base/tool images; the output is
  one OCI image index and per-platform digests recorded in `image-build.json`
  (parsed from the OCI archive index), and every other release-scope image in
  `config/build/bundle-images.yaml` is mirrored by manifest digest (`skopeo`
  preferred, `docker pull`/`save` fallback) into `build/images/<name>.tar` so
  the offline bundle carries an archive for every image.
- `--dry-run` writes synthetic archives and metadata for pipeline dry-runs and
  fixture tests; it never signs or publishes a release.
- No `latest` tag is produced or published.

## 3. Contract 28 phase-1 inputs (U1) and phase-2 write-back (U15)

Two-phase handoff, single final writer:

1. **Phase 1 — U1 inputs** (`config/build/build-inputs.yaml`): source commit,
   operator version, repository, license, and CRD/RBAC/webhook manifest
   refs/digests. U15 recomputes each digest over the repository tree and fails
   on drift. U1 does not build the operator image.
2. **Phase 2 — U15 build and write-back:** U15 builds the image, generates
   SBOM/signature/provenance, validates OLM, and writes the complete release
   manifest with repository, image index digest, version, `sbomRef`,
   `signatureRef`, manifest refs, `olmBundleRef`, license metadata and
   compatibility policy.

```bash
bash platform/distribution/scripts/compose-release-manifest.sh \
  --repo-root . \
  --u1-inputs config/build/build-inputs.yaml \
  --image dist/image-build.json \
  --sbom dist/sbom.json \
  --signature dist/image-signature.json \
  --olm-dir config/olm \
  --out config/build/release-manifest.yaml
```

The composer verifies: U1 input fields + manifest digests, image version/tag/
commit/repository/index digest, both `linux/amd64` and `linux/arm64` platform
digests, SBOM CycloneDX binding to the index digest/version, image signature
against `release-policy/trusted-signers.yaml`, OLM CSV version/CRDs, and
license `Apache-2.0`. Any missing or mismatched input fails closed.

## 4. SBOM, signature, provenance, checksums

```bash
# CycloneDX 1.5 SBOM (image index + per-platform digests + chart/manifests + dependencies)
bash platform/distribution/scripts/sbom.sh --repo-root . \
  --image-build dist/image-build.json --version 0.1.0-alpha.1 --commit <sha> \
  --out dist/sbom.json

# Image signature (cosign-compatible simple-signing payload bound to index digest) + provenance
bash platform/distribution/scripts/sign.sh image --repo-root . \
  --key-file "$RELEASE_ARTIFACT_SIGNING_KEY_FILE" --key-id release-artifact-2026 \
  --repository registry.local/platform/operator-core \
  --index-digest "$INDEX_DIGEST" --version 0.1.0-alpha.1 --commit <sha> \
  --sbom-ref "$SBOM_REF" --sbom dist/sbom.json \
  --platform "linux/amd64=$AMD64_DIGEST" --platform "linux/arm64=$ARM64_DIGEST" \
  --out dist/image-signature.json --provenance-out dist/image-provenance.json

# Verify against the pre-pinned trust anchor (never bundle-supplied keys)
bash platform/distribution/scripts/verify-signature.sh \
  --signature dist/image-signature.json \
  --trust-anchor release-policy/trusted-signers.yaml \
  --repository registry.local/platform/operator-core --digest "$INDEX_DIGEST"
```

`checksums.txt` for published artifacts is generated with
`sha256sum`-compatible lines and signed as an artifact with
`scripts/sign.sh artifact`.

## 5. Release gates (blocking)

The release pipeline reruns all gates after SBOM/signature generation and
before publish:

- secret scan; lint/YAML/actionlint; unit/contract tests
- license gate: permissive allowlist, AGPL never in operator image/binary,
  exceptions require justification + owner + future expiry (expired fail)
- container image scan: Critical/High block
- OLM bundle/CSV validation + `operator-sdk scorecard`
- SBOM CycloneDX validation; signature verification; hardening assertions
  (securityContext defaults: runAsNonRoot, readOnlyRootFilesystem,
  allowPrivilegeEscalation false, drop ALL, seccomp/AppArmor
  RuntimeDefault; no privileged containers; images digest-pinned); no `latest`
- vulnerability DB snapshot freshness and layout; CVE patch-response check
  (open Critical/High > 7 days, others > 30 days block unless an unexpired
  exception exists)
- docs/SECURITY.md presence and required runbooks
- offline bundle validation/import

```bash
bash platform/distribution/scripts/release-gates.sh --mode release \
  --sbom dist/sbom.json --license-sbom dist/sbom.json \
  --scan-report dist/image-scan-report.json \
  --cve-findings dist/cve-findings.json \
  --bundle-dir dist/offline-bundle
```

Release mode is fail-closed: if the SBOM, image scan report, CVE findings file
or offline bundle directory is missing, that gate is recorded as `failed`
(blocking) rather than `skipped`, and any skipped blocking gate blocks the
release result. Only PR mode treats absent optional artifacts as skipped.

## 6. Publish and assemble the offline bundle

1. Publish the image index by digest + semver tag (no `latest`), Helm chart as
   an OCI artifact in the internal registry, manifests, OLM bundle, SBOM,
   signature/provenance and checksums. `scripts/publish.sh` executes the real
   pushes with `skopeo` (images, verified to resolve to the exact digest),
   `helm push` (chart OCI artifact) and `oras push` (SBOM, signature/provenance,
   checksums, manifests and OLM as OCI artifacts). Missing tools fail the step;
   `--dry-run` only prints the plan for review.
2. Assemble the air-gapped bundle:

```bash
bash platform/distribution/scripts/bundle.sh \
  --repo-root . --out dist/offline-bundle \
  --version 0.1.0-alpha.1 --commit <sha> \
  --repository registry.local/platform/operator-core --index-digest "$INDEX_DIGEST" \
  --platform "linux/amd64=$AMD64_DIGEST" --platform "linux/arm64=$ARM64_DIGEST" \
  --sbom dist/sbom.json --image-signature dist/image-signature.json \
  --image-provenance dist/image-provenance.json \
  --images-file config/build/bundle-images.yaml --image-archives-dir dist/images \
  --vuln-db-dir dist/vuln-db \
  --key-file "$RELEASE_ARTIFACT_SIGNING_KEY_FILE" --key-id release-artifact-2026
```

3. Verify: `scripts/bundle.sh verify --dir dist/offline-bundle`.

## 7. Post-release verification and readiness

- Offline import test with network blocked (`make package-test-offline` /
  CI `bundle-import-offline` job): checksums, signature, images by digest,
  Helm chart renders/installs, OLM bundle validates/scorecards, SBOM and
  signature refs resolve, docs present.
- Release readiness (`scripts/release-readiness.sh`): gates green, no open
  P0/P1 defects (`--defects`, required in release mode and produced by
  `scripts/collect-defects.sh` from the defect tracker API or an offline export;
  fails closed when no source is configured), CVE patch-response check passes,
  SECURITY.md present, docs updated, previous-minor upgrade fixture/bundle
  available. The release workflow runs the whole pipeline through
  `scripts/ci-release.sh` stages (`make package-workflow-dryrun` exercises them
  with fixtures and stub tools).
- Upgrade path: bundles include the previous minor release fixture support
  (`scripts/bundle.sh --upgrade-from-fixture <dir>` copies the previous-minor
  upgrade fixture metadata into `docs/upgrade/`).

## 8. Rollback

Rollback never rewrites tags and never uses `latest`. It points the
installation/pointer to the previous immutable, signed semver bundle/index and
verifies its signature before use:

```bash
bash platform/distribution/scripts/rollback.sh \
  --bundle-store /srv/releases/bundles \
  --to v0.1.0-alpha.0 --dry-run
```

`rollback.sh` requires the previous version to exist, be semver, verify against
the trust anchor, and then atomically updates the `current` pointer (or prints
the plan in dry-run mode). Previous artifacts remain immutable in the internal
registry/artifact store.

## Resource and retention assumptions

- CI runner sizing: 4 vCPU / 8 GiB per build job, concurrency 2.
- Artifact storage: ~5 GiB per release; retention of 10 releases (~50 GiB) plus
  90 days of CI artifacts/reports (JUnit/coverage/scan/SBOM).
- Vulnerability DB mirror retained under the same artifact store; weekly
  security and monthly general refresh jobs are owned by U15 Release.
