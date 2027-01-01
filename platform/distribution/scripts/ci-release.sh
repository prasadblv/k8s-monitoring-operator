#!/usr/bin/env bash
# Release pipeline stages shared by the Gitea Actions / GitLab CI templates
# and the workflow dry-run test. Each stage produces the exact artifacts its
# downstream stages consume under RELEASE_DIST_DIR (default
# platform/distribution/dist/release):
#   build/            image-build.json, bundle-images.yaml, images/<name>.tar
#   sbom.json, image-signature.json, image-provenance.json
#   image-scan-report.json, cve-findings.json
#   vuln-db/          vuln-db/index.json + trivy/ + grype/
#   offline-bundle/   air-gapped bundle (signed)
#   release-manifest.yaml, checksums.txt, checksums.sig.json
#   imported-offline/ (post-release offline import verification)
#   defects.json      (release readiness defect ledger)
#
# Usage: ci-release.sh <stage>
#   tag-verify | build | sbom-sign | scan | vuln-db | bundle | manifest |
#   gates | publish | post-release | all
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

cd "$repo_root"
stage="${1:-}"
if [ -z "$stage" ]; then
  echo "usage: ci-release.sh tag-verify|build|sbom-sign|scan|vuln-db|bundle|manifest|gates|publish|post-release|all" >&2
  exit 2
fi

TAG="${RELEASE_TAG:-${GITHUB_REF_NAME:-${CI_COMMIT_TAG:-}}}"
COMMIT="${RELEASE_COMMIT:-${GITHUB_SHA:-${CI_COMMIT_SHA:-}}}"
if [ -n "$TAG" ]; then
  VERSION="${TAG#v}"
fi
VERSION="${VERSION:-${RELEASE_VERSION:-}}"
WORK_DIR="${RELEASE_DIST_DIR:-platform/distribution/dist/release}"
ANCHOR="${RELEASE_TRUST_ANCHOR:-$repo_root/release-policy/trusted-signers.yaml}"
NOW_ARG=()
if [ -n "${RELEASE_NOW:-}" ]; then
  NOW_ARG=(--now "$RELEASE_NOW")
fi

die() { echo "ci-release($stage): $*" >&2; exit 1; }
require_env() {
  local name="$1"
  if [ -z "${!name:-}" ]; then
    die "$name is required"
  fi
}
require_file() {
  if [ ! -f "$1" ]; then
    die "required file not found: $1"
  fi
}

stage_tag_verify() {
  local tag="$TAG"
  [ -n "$tag" ] || tag="v${VERSION:-}"
  [ -n "${tag#v}" ] || die "release tag/version is required (RELEASE_TAG/GITHUB_REF_NAME/CI_COMMIT_TAG)"
  bash platform/distribution/scripts/tag-verify.sh \
    --tag "$tag" --repo "${RELEASE_TAG_REPO:-.}" --trust-anchor "$ANCHOR"
}

stage_build() {
  require_env VERSION
  require_env COMMIT
  if [ "${CI_PIPELINE_DRY_RUN:-0}" = "1" ]; then
    echo "DRY-RUN fixture build (synthetic archives; CI_PIPELINE_DRY_RUN=1 only for pipeline wiring tests)"
    bash platform/distribution/scripts/build-multiarch.sh \
      --repo-root "$repo_root" --version "$VERSION" --commit "$COMMIT" \
      --out-dir "$WORK_DIR/build" --dry-run
  else
    bash platform/distribution/scripts/build-multiarch.sh \
      --repo-root "$repo_root" --version "$VERSION" --commit "$COMMIT" \
      --out-dir "$WORK_DIR/build"
  fi
  require_file "$WORK_DIR/build/image-build.json"
  require_file "$WORK_DIR/build/bundle-images.yaml"
}

stage_sbom_sign() {
  require_env VERSION
  require_env COMMIT
  require_env RELEASE_SIGNING_KEY_FILE
  require_env RELEASE_SIGNING_KEY_ID
  local image_build="$WORK_DIR/build/image-build.json"
  require_file "$image_build"
  local repo index amd arm sbom_digest sbom_ref
  repo="$(jq -r .repository "$image_build")"
  index="$(jq -r .indexDigest "$image_build")"
  amd="$(jq -r '.platforms["linux/amd64"]' "$image_build")"
  arm="$(jq -r '.platforms["linux/arm64"]' "$image_build")"
  bash platform/distribution/scripts/sbom.sh \
    --image-build "$image_build" --out "$WORK_DIR/sbom.json" "${NOW_ARG[@]}"
  sbom_digest="sha256:$(sha256_file "$WORK_DIR/sbom.json")"
  sbom_ref="oci://${repo}-sbom@${sbom_digest}"
  bash platform/distribution/scripts/sign.sh image \
    --key-file "$RELEASE_SIGNING_KEY_FILE" --key-id "$RELEASE_SIGNING_KEY_ID" \
    --repository "$repo" --index-digest "$index" \
    --version "$VERSION" --commit "$COMMIT" \
    --sbom-ref "$sbom_ref" --sbom-digest "$sbom_digest" \
    --platform "linux/amd64=$amd" --platform "linux/arm64=$arm" \
    --out "$WORK_DIR/image-signature.json" \
    --provenance-out "$WORK_DIR/image-provenance.json" "${NOW_ARG[@]}"
  bash platform/distribution/scripts/verify-signature.sh \
    --signature "$WORK_DIR/image-signature.json" --trust-anchor "$ANCHOR" \
    --repository "$repo" --digest "$index" "${NOW_ARG[@]}"
}

stage_scan() {
  local image_archive="$WORK_DIR/build/images/operator-core.tar"
  require_file "$image_archive"
  bash platform/distribution/scripts/image-scan.sh \
    --image-file "$image_archive" \
    --report-out "$WORK_DIR/image-scan-report.json" \
    --cve-findings-out "$WORK_DIR/cve-findings.json" \
    --require-scanner "${NOW_ARG[@]}"
  bash platform/distribution/scripts/cve-check.sh \
    --findings "$WORK_DIR/cve-findings.json" "${NOW_ARG[@]}"
}

stage_vuln_db() {
  local mirror="${VULN_DB_MIRROR:-/srv/offline-mirrors/vuln-db}"
  if [ ! -d "$mirror" ]; then
    die "vulnerability DB mirror directory not found: $mirror (mount the offline mirror or set VULN_DB_MIRROR)"
  fi
  bash platform/distribution/scripts/fetch-vuln-db.sh \
    --mirror "$mirror" --out "$WORK_DIR/vuln-db" \
    --max-age "${VULN_DB_MAX_AGE:-168h}" "${NOW_ARG[@]}"
}

stage_bundle() {
  require_env VERSION
  require_env COMMIT
  require_env RELEASE_SIGNING_KEY_FILE
  require_env RELEASE_SIGNING_KEY_ID
  local image_build="$WORK_DIR/build/image-build.json"
  require_file "$image_build"
  require_file "$WORK_DIR/sbom.json"
  require_file "$WORK_DIR/image-signature.json"
  require_file "$WORK_DIR/image-provenance.json"
  [ -d "$WORK_DIR/vuln-db" ] || die "vulnerability DB directory missing: $WORK_DIR/vuln-db (run the vuln-db stage first)"
  local repo index amd arm
  repo="$(jq -r .repository "$image_build")"
  index="$(jq -r .indexDigest "$image_build")"
  amd="$(jq -r '.platforms["linux/amd64"]' "$image_build")"
  arm="$(jq -r '.platforms["linux/arm64"]' "$image_build")"
  bash platform/distribution/scripts/bundle.sh \
    --repo-root "$repo_root" --out "$WORK_DIR/offline-bundle" \
    --version "$VERSION" --commit "$COMMIT" \
    --repository "$repo" --index-digest "$index" \
    --platform "linux/amd64=$amd" --platform "linux/arm64=$arm" \
    --sbom "$WORK_DIR/sbom.json" \
    --image-signature "$WORK_DIR/image-signature.json" \
    --image-provenance "$WORK_DIR/image-provenance.json" \
    --images-file "$WORK_DIR/build/bundle-images.yaml" \
    --image-archives-dir "$WORK_DIR/build/images" \
    --vuln-db-dir "$WORK_DIR/vuln-db" \
    --key-file "$RELEASE_SIGNING_KEY_FILE" --key-id "$RELEASE_SIGNING_KEY_ID" \
    --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
  bash platform/distribution/scripts/bundle.sh verify \
    --dir "$WORK_DIR/offline-bundle" --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
}

stage_manifest() {
  require_env VERSION
  require_env COMMIT
  require_env RELEASE_SIGNING_KEY_FILE
  require_env RELEASE_SIGNING_KEY_ID
  require_file "$WORK_DIR/build/image-build.json"
  require_file "$WORK_DIR/sbom.json"
  require_file "$WORK_DIR/image-signature.json"
  bash platform/distribution/scripts/compose-release-manifest.sh \
    --repo-root "$repo_root" \
    --u1-inputs "$repo_root/config/build/build-inputs.yaml" \
    --image "$WORK_DIR/build/image-build.json" \
    --sbom "$WORK_DIR/sbom.json" \
    --signature "$WORK_DIR/image-signature.json" \
    --trust-anchor "$ANCHOR" \
    --out "$WORK_DIR/release-manifest.yaml" "${NOW_ARG[@]}"
  run_distctl manifest validate --file "$WORK_DIR/release-manifest.yaml"
  # Deterministic sha256 release checksum manifest over the published files.
  : > "$WORK_DIR/checksums.txt"
  for f in sbom.json image-signature.json image-provenance.json release-manifest.yaml image-scan-report.json cve-findings.json; do
    if [ -f "$WORK_DIR/$f" ]; then
      printf '%s  %s\n' "$(sha256_file "$WORK_DIR/$f")" "$f" >> "$WORK_DIR/checksums.txt"
    fi
  done
  bash platform/distribution/scripts/sign.sh artifact \
    --key-file "$RELEASE_SIGNING_KEY_FILE" --key-id "$RELEASE_SIGNING_KEY_ID" \
    --artifact "$WORK_DIR/checksums.txt" --name checksums.txt \
    --out "$WORK_DIR/checksums.sig.json"
  bash platform/distribution/scripts/verify-signature.sh \
    --signature "$WORK_DIR/checksums.sig.json" --trust-anchor "$ANCHOR" \
    --artifact "$WORK_DIR/checksums.txt" --name checksums.txt "${NOW_ARG[@]}"
}

stage_gates() {
  require_file "$WORK_DIR/sbom.json"
  require_file "$WORK_DIR/image-scan-report.json"
  require_file "$WORK_DIR/cve-findings.json"
  [ -d "$WORK_DIR/offline-bundle" ] || die "offline bundle missing: $WORK_DIR/offline-bundle (run the bundle stage first)"
  bash platform/distribution/scripts/release-gates.sh \
    --repo-root "$repo_root" --mode release \
    --sbom "$WORK_DIR/sbom.json" --license-sbom "$WORK_DIR/sbom.json" \
    --scan-report "$WORK_DIR/image-scan-report.json" \
    --cve-findings "$WORK_DIR/cve-findings.json" \
    --bundle-dir "$WORK_DIR/offline-bundle" \
    --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
  bash platform/distribution/scripts/olm-validate.sh \
    --repo-root "$repo_root" --scorecard --require-scorecard
}

stage_publish() {
  require_env VERSION
  require_file "$WORK_DIR/build/image-build.json"
  require_file "$WORK_DIR/build/images/operator-core.tar"
  require_file "$WORK_DIR/sbom.json"
  require_file "$WORK_DIR/image-signature.json"
  require_file "$WORK_DIR/image-provenance.json"
  require_file "$WORK_DIR/checksums.txt"
  require_file "$WORK_DIR/checksums.sig.json"
  local repo index chart_repo
  repo="$(jq -r .repository "$WORK_DIR/build/image-build.json")"
  index="$(jq -r .indexDigest "$WORK_DIR/build/image-build.json")"
  chart_repo="${CHART_REPOSITORY:-${repo%/*}/charts}"
  bash platform/distribution/scripts/publish.sh \
    --version "$VERSION" --repository "$repo" --index-digest "$index" \
    --image-archive "$WORK_DIR/build/images/operator-core.tar" \
    --images-file "$WORK_DIR/build/bundle-images.yaml" \
    --image-archives-dir "$WORK_DIR/build/images" \
    --chart-dir "$repo_root/config/helm/operator-core" \
    --chart-repository "$chart_repo" \
    --sbom "$WORK_DIR/sbom.json" \
    --signature "$WORK_DIR/image-signature.json" \
    --provenance "$WORK_DIR/image-provenance.json" \
    --checksums "$WORK_DIR/checksums.txt" \
    --checksums-signature "$WORK_DIR/checksums.sig.json" \
    --manifests-path "$repo_root/config/crd/bases" \
    --manifests-path "$repo_root/config/rbac/role.yaml" \
    --manifests-path "$repo_root/config/webhook/webhook.yaml" \
    --manifests-path "$repo_root/config/manager" \
    --olm-dir "$repo_root/config/olm" \
    --artifact-repository "$repo"
}

stage_post_release() {
  [ -d "$WORK_DIR/offline-bundle" ] || die "offline bundle missing: $WORK_DIR/offline-bundle"
  require_file "$WORK_DIR/image-scan-report.json"
  require_file "$WORK_DIR/cve-findings.json"
  require_file "$WORK_DIR/sbom.json"
  bash platform/distribution/scripts/bundle-import.sh --offline \
    --bundle "$WORK_DIR/offline-bundle" --target "$WORK_DIR/imported-offline" \
    --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
  bash platform/distribution/scripts/bundle.sh verify \
    --dir "$WORK_DIR/offline-bundle" --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
  local defect_args=()
  if [ -n "${DEFECTS_SOURCE_JSON:-}" ]; then
    defect_args+=(--from-json "$DEFECTS_SOURCE_JSON")
  fi
  bash platform/distribution/scripts/collect-defects.sh \
    --out "$WORK_DIR/defects.json" "${defect_args[@]}" "${NOW_ARG[@]}"
  bash platform/distribution/scripts/release-readiness.sh \
    --repo-root "$repo_root" --mode release \
    --sbom "$WORK_DIR/sbom.json" --license-sbom "$WORK_DIR/sbom.json" \
    --scan-report "$WORK_DIR/image-scan-report.json" \
    --cve-findings "$WORK_DIR/cve-findings.json" \
    --bundle-dir "$WORK_DIR/offline-bundle" \
    --defects "$WORK_DIR/defects.json" \
    --trust-anchor "$ANCHOR" "${NOW_ARG[@]}"
}

run_stage() {
  case "$1" in
    tag-verify) stage_tag_verify ;;
    build) stage_build ;;
    sbom-sign) stage_sbom_sign ;;
    scan) stage_scan ;;
    vuln-db) stage_vuln_db ;;
    bundle) stage_bundle ;;
    manifest) stage_manifest ;;
    gates) stage_gates ;;
    publish) stage_publish ;;
    post-release) stage_post_release ;;
    *) echo "unknown ci-release stage: $1" >&2; exit 2 ;;
  esac
}

if [ "$stage" = "all" ]; then
  for s in tag-verify build sbom-sign scan vuln-db bundle manifest gates publish post-release; do
    echo "== ci-release stage: $s =="
    ( stage="$s"; run_stage "$s" )
  done
else
  run_stage "$stage"
fi
