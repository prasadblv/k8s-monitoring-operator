#!/usr/bin/env bash
# Publish release artifacts to the internal OCI registry / artifact store.
# Digest-addressed, semver tags only, never `latest`:
#   - operator image index (linux/amd64 + linux/arm64) pushed from its OCI
#     archive to <repository>:v<version> and verified to resolve to the exact
#     index digest
#   - every other release-scope image from bundle-images.yaml pushed by digest
#     and verified
#   - Helm chart pushed as an OCI artifact with `helm push`
#   - manifests, OLM bundle, SBOM, signature/provenance and checksums pushed as
#     OCI artifacts with `oras push`
# --dry-run prints the plan and the exact commands without touching a registry.
# Required tools when publishing for real: skopeo, helm, oras. Missing tools are
# a hard failure (never a silent skip).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

version=""
repository=""
index_digest=""
dry_run=0
image_archive=""
images_file=""
image_archives_dir=""
chart_dir="$repo_root/config/helm/operator-core"
chart_repository=""
sbom=""
signature=""
provenance=""
checksums=""
checksums_signature=""
manifests_paths=()
olm_dir="$repo_root/config/olm"
artifact_repository=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --version) version="$2"; shift 2 ;;
    --version=*) version="${1#*=}"; shift ;;
    --repository) repository="$2"; shift 2 ;;
    --repository=*) repository="${1#*=}"; shift ;;
    --index-digest) index_digest="$2"; shift 2 ;;
    --index-digest=*) index_digest="${1#*=}"; shift ;;
    --image-archive) image_archive="$2"; shift 2 ;;
    --image-archive=*) image_archive="${1#*=}"; shift ;;
    --images-file) images_file="$2"; shift 2 ;;
    --images-file=*) images_file="${1#*=}"; shift ;;
    --image-archives-dir) image_archives_dir="$2"; shift 2 ;;
    --image-archives-dir=*) image_archives_dir="${1#*=}"; shift ;;
    --chart-dir) chart_dir="$2"; shift 2 ;;
    --chart-dir=*) chart_dir="${1#*=}"; shift ;;
    --chart-repository) chart_repository="$2"; shift 2 ;;
    --chart-repository=*) chart_repository="${1#*=}"; shift ;;
    --sbom) sbom="$2"; shift 2 ;;
    --sbom=*) sbom="${1#*=}"; shift ;;
    --signature) signature="$2"; shift 2 ;;
    --signature=*) signature="${1#*=}"; shift ;;
    --provenance) provenance="$2"; shift 2 ;;
    --provenance=*) provenance="${1#*=}"; shift ;;
    --checksums) checksums="$2"; shift 2 ;;
    --checksums=*) checksums="${1#*=}"; shift ;;
    --checksums-signature) checksums_signature="$2"; shift 2 ;;
    --checksums-signature=*) checksums_signature="${1#*=}"; shift ;;
    --manifests-path) manifests_paths+=("$2"); shift 2 ;;
    --manifests-path=*) manifests_paths+=("${1#*=}"); shift ;;
    --olm-dir) olm_dir="$2"; shift 2 ;;
    --olm-dir=*) olm_dir="${1#*=}"; shift ;;
    --artifact-repository) artifact_repository="$2"; shift 2 ;;
    --artifact-repository=*) artifact_repository="${1#*=}"; shift ;;
    --dry-run) dry_run=1; shift ;;
    --execute) dry_run=0; shift ;;
    *) echo "unknown publish flag: $1" >&2; exit 2 ;;
  esac
done
if [ -z "$version" ] || [ -z "$repository" ] || [ -z "$index_digest" ]; then
  echo "usage: publish.sh --version VERSION --repository REPO --index-digest sha256:... [--image-archive FILE --images-file FILE --image-archives-dir DIR --sbom FILE --signature FILE --provenance FILE --checksums FILE --checksums-signature FILE --chart-dir DIR --olm-dir DIR] [--dry-run]" >&2
  exit 2
fi
case "$version" in
  latest|*latest*) echo "refusing to publish latest version" >&2; exit 2 ;;
esac
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "version '$version' must be semver without leading v" >&2
  exit 2
fi
if ! [[ "$index_digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "index digest '$index_digest' must be sha256:<64 lowercase hex>" >&2
  exit 2
fi
if ! [[ "$repository" == */* ]] || [[ "$repository" =~ ^(docker\.io|index\.docker\.io|ghcr\.io|quay\.io|gcr\.io|public\.ecr\.aws)/ ]]; then
  echo "repository '$repository' must be an internal registry reference" >&2
  exit 2
fi
[ -n "$chart_repository" ] || chart_repository="${repository%/*}/charts"
[ -n "$artifact_repository" ] || artifact_repository="$repository"

echo "publish plan (digest-addressed, internal registry only):"
echo "  1. operator image index ${repository}:v${version} (must resolve to ${index_digest})"
echo "  2. release-scope images from ${images_file:-<none>} pushed to their internal repositories (semver versions, no latest)"
echo "  3. Helm chart ${chart_dir} pushed to oci://${chart_repository} (chart semver version)"
echo "  4. SBOM, signature/provenance, checksums and manifests/OLM pushed to ${artifact_repository}-sbom/-signatures/-checksums/-manifests/-olm-bundle at v${version}"
echo "  no latest tag is created or moved; previous tags remain immutable"

if [ "$dry_run" -eq 1 ]; then
  echo "DRY-RUN: publish plan printed; nothing pushed"
  exit 0
fi

missing=0
for tool in skopeo helm oras; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "missing publish tool: $tool" >&2
    missing=1
  fi
done
if [ "$missing" -ne 0 ]; then
  echo "publish failed: required tools (skopeo/helm/oras) are not installed on this runner; nothing was published" >&2
  exit 1
fi

require_file() {
  if [ -z "$2" ] || [ ! -f "$2" ]; then
    echo "publish failed: missing required artifact for $1: ${2:-<unset>}" >&2
    exit 1
  fi
}
require_file "--image-archive" "$image_archive"
require_file "--sbom" "$sbom"
require_file "--signature" "$signature"
require_file "--provenance" "$provenance"
require_file "--checksums" "$checksums"
require_file "--checksums-signature" "$checksums_signature"
if [ -z "$images_file" ] || [ -z "$image_archives_dir" ]; then
  echo "publish failed: --images-file and --image-archives-dir are required to mirror release-scope images" >&2
  exit 1
fi
require_file "--images-file" "$images_file"

work="$(mktemp -d "$dist_dir/.publish.XXXXXX")"
trap 'rm -rf "$work"' EXIT

verify_pushed_digest() {
  local ref="$1" expected="$2" actual
  actual="$(skopeo inspect --format '{{.Digest}}' "docker://${ref}" | tr -d '\r\n')"
  if [ "$actual" != "$expected" ]; then
    echo "publish failed: ${ref} resolves to ${actual:-<empty>}, expected ${expected}" >&2
    exit 1
  fi
}

echo "== operator image index =="
skopeo copy --all "oci-archive:${image_archive}" "docker://${repository}:v${version}"
verify_pushed_digest "${repository}:v${version}" "$index_digest"

echo "== release-scope images =="
run_distctl images list --file "$images_file" --out "$work/images.json" >/dev/null
image_count=0
while IFS=$'\t' read -r name role repo img_version digest; do
  [ -n "$name" ] || continue
  image_count=$((image_count + 1))
  [ "$role" = "operator" ] && continue
  case "$img_version" in
    latest|*latest*) echo "publish failed: image ${name} uses forbidden latest version" >&2; exit 1 ;;
  esac
  if ! [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "publish failed: image ${name} digest '${digest}' is not pinned sha256" >&2
    exit 1
  fi
  archive="${image_archives_dir}/${name}.tar"
  require_file "image archive ${name}" "$archive"
  ref="${repo}:${img_version}"
  echo "pushing ${name} -> ${ref} (expected digest ${digest})"
  skopeo copy --all "oci-archive:${archive}" "docker://${ref}"
  verify_pushed_digest "$ref" "$digest"
done < <(jq -r '.[] | [.name,.role,.repository,.version,.digest] | @tsv' "$work/images.json")
if [ "$image_count" -eq 0 ]; then
  echo "publish failed: images file lists no images" >&2
  exit 1
fi

echo "== Helm chart OCI artifact =="
chart_version="$(awk '/^version:[[:space:]]*/ {gsub(/["'\'']/,"",$2); print $2; exit}' "$chart_dir/Chart.yaml")"
if [ -z "$chart_version" ] || [ "$chart_version" = "latest" ]; then
  echo "publish failed: chart version '${chart_version}' is missing or latest" >&2
  exit 1
fi
if ! [[ "$chart_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "publish failed: chart version '${chart_version}' must be semver" >&2
  exit 1
fi
mkdir -p "$work/chart"
helm package "$chart_dir" -d "$work/chart" >/dev/null
chart_tgz="$(find "$work/chart" -maxdepth 1 -name '*.tgz' -type f | head -n 1)"
if [ -z "$chart_tgz" ]; then
  echo "publish failed: helm package did not produce a chart archive" >&2
  exit 1
fi
helm push "$chart_tgz" "oci://${chart_repository}"

echo "== manifests, OLM, SBOM, signature/provenance and checksums as OCI artifacts =="
for p in "${manifests_paths[@]}"; do
  if [ ! -e "$p" ]; then
    echo "publish failed: manifest path not found: $p" >&2
    exit 1
  fi
done
if [ "${#manifests_paths[@]}" -eq 0 ]; then
  manifests_paths=("$repo_root/config/crd/bases" "$repo_root/config/rbac/role.yaml" "$repo_root/config/webhook/webhook.yaml" "$repo_root/config/manager")
fi
if [ ! -d "$olm_dir" ]; then
  echo "publish failed: OLM directory not found: $olm_dir" >&2
  exit 1
fi
# Deterministic archives for the directory-based artifacts.
manifest_rels=()
for p in "${manifests_paths[@]}"; do
  case "$p" in
    "$repo_root"/*) manifest_rels+=("${p#$repo_root/}") ;;
    *) manifest_rels+=("$p") ;;
  esac
done
tar -czf "$work/manifests.tar.gz" -C "$repo_root" "${manifest_rels[@]}"
tar -czf "$work/olm.tar.gz" -C "$olm_dir" .

artifact_tag="v${version}"
oras push "${artifact_repository}-sbom:${artifact_tag}" "${sbom}:application/vnd.cyclonedx+json"
oras push "${artifact_repository}-signatures:${artifact_tag}" \
  "${signature}:application/vnd.monitoring.signature+json" \
  "${provenance}:application/vnd.in-toto+json"
oras push "${artifact_repository}-checksums:${artifact_tag}" \
  "${checksums}:application/vnd.monitoring.checksums+text" \
  "${checksums_signature}:application/vnd.monitoring.signature+json"
oras push "${artifact_repository}-manifests:${artifact_tag}" "${work}/manifests.tar.gz:application/gzip"
oras push "${artifact_repository}-olm-bundle:${artifact_tag}" "${work}/olm.tar.gz:application/gzip"

echo "publishing completed: operator index ${repository}:v${version}@${index_digest}, chart oci://${chart_repository}@${chart_version}, artifacts at ${artifact_tag}"
