#!/usr/bin/env bash
# Workflow dry-run test: exercises every ci-release.sh stage that the release
# workflows invoke, with fixture outputs and stub external tools (trivy,
# operator-sdk, skopeo, helm, oras). Any flag/path drift between the CI
# templates and the packaging scripts fails here without network access.
# Also asserts release gates fail closed, a Critical image finding fails the
# scan, and an open P1 defect blocks release readiness.
set -euo pipefail
# shellcheck source=../scripts/lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/../scripts" && pwd)/lib.sh"

cd "$repo_root"
work="$(mktemp -d "$dist_dir/.wf-dryrun.XXXXXX")"
trap 'rm -rf "$work"' EXIT

NOW="2027-01-01T00:00:00Z"
PUB="2026-12-31T00:00:00Z"
COMMIT="0123456789abcdef0123456789abcdef01234567"
VERSION="0.1.0-alpha.1"
TAG="v$VERSION"
DIST="$work/dist"
BIN="$work/bin"
mkdir -p "$BIN"

fail() { echo "FAIL: $*" >&2; exit 1; }

echo "== fixtures: ephemeral keys, trust anchor, offline mirror, signed tag repo =="
run_distctl keygen trust-fixture --out-dir "$work/keys" >/dev/null
run_distctl fixture vuln-db-mirror --out "$work/mirror" --published-at "$PUB" >/dev/null
ANCHOR="$work/keys/trusted-signers.yaml"

git init -q "$work/tagrepo"
git -C "$work/tagrepo" config user.email "ci@example.test"
git -C "$work/tagrepo" config user.name "CI Fixture"
printf 'fixture\n' > "$work/tagrepo/README.md"
git -C "$work/tagrepo" add README.md
git -C "$work/tagrepo" commit -q -m "fixture commit"
run_distctl tag create --repo "$work/tagrepo" --tag "$TAG" --commit HEAD \
  --key-file "$work/keys/tag.key" --key-id fixture-tag-key --message "Fixture release" >/dev/null

echo "== stub external tools (validate inputs/paths, record invocations) =="
cat > "$BIN/trivy" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
out=""
input=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output) out="$2"; shift 2 ;;
    --input) input="$2"; shift 2 ;;
    *) shift ;;
  esac
done
[ -n "$out" ] || { echo "trivy stub: missing --output" >&2; exit 1; }
if [ -n "$input" ] && [ ! -f "$input" ]; then
  echo "trivy stub: image archive not found: $input" >&2
  exit 1
fi
sev="${STUB_TRIVY_SEVERITY:-}"
if [ -n "$sev" ]; then
  printf '{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-STUB-1","Severity":"%s","PkgName":"stub-pkg","InstalledVersion":"1.0","PublishedDate":"2026-12-31T00:00:00Z"}]}]}\n' "$sev" > "$out"
else
  printf '{"SchemaVersion":2,"Results":[]}\n' > "$out"
fi
EOF
cat > "$BIN/operator-sdk" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[ "${1:-}" = "scorecard" ] || { echo "operator-sdk stub: expected scorecard" >&2; exit 1; }
[ -d "${2:-}" ] || { echo "operator-sdk stub: bundle dir missing: ${2:-}" >&2; exit 1; }
echo "scorecard passed (stub)"
EOF
cat > "$BIN/skopeo" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
log="${SKOPEO_STUB_LOG:-/dev/null}"
cmd="${1:-}"; shift || true
case "$cmd" in
  copy)
    src=""; dst=""
    for a in "$@"; do
      case "$a" in
        oci-archive:*) src="${a#oci-archive:}" ;;
        docker://*) dst="${a#docker://}" ;;
      esac
    done
    [ -f "$src" ] || { echo "skopeo stub: source archive missing: $src" >&2; exit 1; }
    case "$dst" in
      *:latest|*latest*) echo "skopeo stub: refusing latest destination $dst" >&2; exit 1 ;;
    esac
    printf 'copy %s -> %s\n' "$src" "$dst" >> "$log"
    ;;
  inspect)
    ref=""
    for a in "$@"; do
      case "$a" in docker://*) ref="${a#docker://}" ;; esac
    done
    digest="$(awk -F'\t' -v r="$ref" '$1==r {print $2}' "${SKOPEO_STUB_MAP:?SKOPEO_STUB_MAP required}")"
    [ -n "$digest" ] || { echo "skopeo stub: no digest mapping for $ref" >&2; exit 1; }
    printf '%s\n' "$digest"
    ;;
  *) echo "skopeo stub: unsupported command: $cmd" >&2; exit 1 ;;
esac
EOF
cat > "$BIN/helm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
log="${HELM_STUB_LOG:-/dev/null}"
cmd="${1:-}"; shift || true
case "$cmd" in
  package)
    chart_dir=""; dest=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -d) dest="$2"; shift 2 ;;
        *) chart_dir="$1"; shift ;;
      esac
    done
    [ -f "$chart_dir/Chart.yaml" ] || { echo "helm stub: Chart.yaml not found in ${chart_dir:-<unset>}" >&2; exit 1; }
    mkdir -p "$dest"
    printf 'chart-tgz' > "$dest/operator-core-chart.tgz"
    ;;
  push)
    tgz="${1:-}"; repo="${2:-}"
    [ -f "$tgz" ] || { echo "helm stub: chart tgz missing: ${tgz:-<unset>}" >&2; exit 1; }
    [ -n "$repo" ] || { echo "helm stub: missing repository" >&2; exit 1; }
    printf 'push %s -> %s\n' "$tgz" "$repo" >> "$log"
    ;;
  *) echo "helm stub: unsupported command: $cmd" >&2; exit 1 ;;
esac
EOF
cat > "$BIN/oras" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
log="${ORAS_STUB_LOG:-/dev/null}"
[ "${1:-}" = "push" ] || { echo "oras stub: expected push" >&2; exit 1; }
shift
ref="${1:-}"; shift || true
case "$ref" in
  *:latest|*latest*) echo "oras stub: refusing latest destination $ref" >&2; exit 1 ;;
esac
[ "$#" -gt 0 ] || { echo "oras stub: no files for $ref" >&2; exit 1; }
for arg in "$@"; do
  path="${arg%%:*}"
  [ -f "$path" ] || { echo "oras stub: file missing: $path" >&2; exit 1; }
done
printf 'push %s <- %s\n' "$ref" "$*" >> "$log"
EOF
chmod +x "$BIN"/*

export PATH="$BIN:$PATH"
export SKOPEO_STUB_LOG="$work/skopeo.log"
export HELM_STUB_LOG="$work/helm.log"
export ORAS_STUB_LOG="$work/oras.log"
export SKOPEO_STUB_MAP="$work/skopeo-map.tsv"
: > "$SKOPEO_STUB_LOG"; : > "$HELM_STUB_LOG"; : > "$ORAS_STUB_LOG"

export RELEASE_TAG="$TAG"
export RELEASE_COMMIT="$COMMIT"
export RELEASE_SIGNING_KEY_FILE="$work/keys/artifact.key"
export RELEASE_SIGNING_KEY_ID="fixture-artifact-key"
export RELEASE_TRUST_ANCHOR="$ANCHOR"
export RELEASE_DIST_DIR="$DIST"
export RELEASE_NOW="$NOW"
export RELEASE_TAG_REPO="$work/tagrepo"
export VULN_DB_MIRROR="$work/mirror"
export CI_PIPELINE_DRY_RUN=1
printf '[{"number":10,"title":"resolved issue","state":"closed","labels":["priority/P0"]}]\n' > "$work/defects-in.json"
export DEFECTS_SOURCE_JSON="$work/defects-in.json"

echo "== stage: tag-verify =="
bash platform/distribution/scripts/ci-release.sh tag-verify

echo "== stage: build (fixture dry-run) =="
bash platform/distribution/scripts/ci-release.sh build
[ -f "$DIST/build/image-build.json" ] || fail "build stage missing image-build.json"
[ -f "$DIST/build/bundle-images.yaml" ] || fail "build stage missing bundle-images.yaml"
[ -f "$DIST/build/images/operator-core.tar" ] || fail "build stage missing operator archive"

echo "== stage: sbom-sign =="
bash platform/distribution/scripts/ci-release.sh sbom-sign
for f in sbom.json image-signature.json image-provenance.json; do
  [ -f "$DIST/$f" ] || fail "sbom-sign stage missing $f"
done

echo "== stage: scan =="
bash platform/distribution/scripts/ci-release.sh scan
[ -f "$DIST/image-scan-report.json" ] || fail "scan stage missing image-scan-report.json"
[ -f "$DIST/cve-findings.json" ] || fail "scan stage missing cve-findings.json"
bash platform/distribution/scripts/image-scan.sh --report "$DIST/image-scan-report.json" --now "$NOW" >/dev/null

echo "== stage: vuln-db =="
bash platform/distribution/scripts/ci-release.sh vuln-db
[ -f "$DIST/vuln-db/index.json" ] || fail "vuln-db stage missing index.json"

echo "== negative: wrong-schema image scan reports fail the gate =="
printf '{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-RAW-1","Severity":"CRITICAL","PkgName":"x","InstalledVersion":"1.0"}]}]}\n' > "$work/raw-trivy-critical.json"
if bash platform/distribution/scripts/image-scan.sh --report "$work/raw-trivy-critical.json" >/dev/null 2>&1; then
  fail "raw trivy report with a CRITICAL finding must fail the image scan gate"
fi
printf '{}\n' > "$work/empty-scan.json"
if bash platform/distribution/scripts/image-scan.sh --report "$work/empty-scan.json" >/dev/null 2>&1; then
  fail "empty JSON object must fail the image scan gate"
fi
printf '{"findings":[]}\n' > "$work/no-metadata-scan.json"
if bash platform/distribution/scripts/image-scan.sh --report "$work/no-metadata-scan.json" >/dev/null 2>&1; then
  fail "scan report missing metadata must fail the image scan gate"
fi

echo "== stage: bundle =="
bash platform/distribution/scripts/ci-release.sh bundle
[ -f "$DIST/offline-bundle/bundle-index.json" ] || fail "bundle stage missing bundle-index.json"

echo "== stage: manifest =="
bash platform/distribution/scripts/ci-release.sh manifest
for f in release-manifest.yaml checksums.txt checksums.sig.json; do
  [ -f "$DIST/$f" ] || fail "manifest stage missing $f"
done

echo "== stage: gates =="
bash platform/distribution/scripts/ci-release.sh gates

echo "== stage: publish =="
run_distctl images list --file "$DIST/build/bundle-images.yaml" --out "$work/images.json" >/dev/null
{
  printf '%s\t%s\n' "$(jq -r '.repository + ":v" + .version' "$DIST/build/image-build.json")" "$(jq -r .indexDigest "$DIST/build/image-build.json")"
  jq -r '.[] | "\(.repository):\(.version)\t\(.digest)"' "$work/images.json"
} > "$SKOPEO_STUB_MAP"
bash platform/distribution/scripts/ci-release.sh publish
[ "$(wc -l < "$SKOPEO_STUB_LOG" | tr -d ' ')" -eq 9 ] || fail "expected 9 image pushes (operator + 8 release-scope images), got $(cat "$SKOPEO_STUB_LOG")"
[ "$(wc -l < "$HELM_STUB_LOG" | tr -d ' ')" -eq 1 ] || fail "expected 1 helm chart push, got $(cat "$HELM_STUB_LOG")"
[ "$(wc -l < "$ORAS_STUB_LOG" | tr -d ' ')" -eq 5 ] || fail "expected 5 oras artifact pushes, got $(cat "$ORAS_STUB_LOG")"
if grep -q 'latest' "$SKOPEO_STUB_LOG" "$HELM_STUB_LOG" "$ORAS_STUB_LOG"; then
  fail "publish pushed a latest tag"
fi
grep -q 'oci://' "$HELM_STUB_LOG" || fail "chart push not targeting OCI repository"
grep -q -- '-sbom:v' "$ORAS_STUB_LOG" || fail "sbom not pushed as OCI artifact"

echo "== stage: post-release =="
bash platform/distribution/scripts/ci-release.sh post-release
for f in imported-offline/import-report.json defects.json; do
  [ -f "$DIST/$f" ] || fail "post-release stage missing $f"
done

echo "== negative: Critical image finding fails the scan stage =="
mkdir -p "$work/negscan"
cp -R "$DIST/build" "$work/negscan/build"
if STUB_TRIVY_SEVERITY=CRITICAL RELEASE_DIST_DIR="$work/negscan" \
  bash platform/distribution/scripts/ci-release.sh scan >"$work/negscan.log" 2>&1; then
  fail "Critical image finding must fail the scan stage"
fi
[ -f "$work/negscan/cve-findings.json" ] || fail "failed scan should still write cve findings"
grep -q 'CVE-STUB-1' "$work/negscan/cve-findings.json" || fail "cve findings missing the Critical finding"

echo "== negative: overdue open CVE fails the patch-response gate =="
printf '{"findings":[{"id":"CVE-OLD","severity":"CRITICAL","openedAt":"2026-12-01T00:00:00Z","status":"open"}]}\n' > "$work/cve-old.json"
if bash platform/distribution/scripts/cve-check.sh --findings "$work/cve-old.json" --now "$NOW" >/dev/null 2>&1; then
  fail "overdue Critical CVE must fail the CVE patch-response gate"
fi

echo "== negative: release gates fail closed when mandatory artifacts are missing =="
if bash platform/distribution/scripts/release-gates.sh --repo-root "$repo_root" --mode release \
  --sbom "$DIST/sbom.json" --license-sbom "$DIST/sbom.json" \
  --trust-anchor "$ANCHOR" --now "$NOW" > "$work/gates-missing.json" 2>/dev/null; then
  fail "release gates must fail when image-scan/cve/bundle artifacts are missing"
fi
grep -q '"passed": false' "$work/gates-missing.json" || fail "release gates result should report passed false"
if grep -q '"status": "skipped"' "$work/gates-missing.json"; then
  fail "release gates must not mark mandatory gates as skipped when inputs are missing"
fi

echo "== negative: open P1 defect blocks release readiness =="
printf '{"defects":[{"id":"DEF-9","priority":"P1","status":"open","title":"blocker"}]}\n' > "$work/defects-open.json"
if bash platform/distribution/scripts/release-readiness.sh --repo-root "$repo_root" --mode release \
  --sbom "$DIST/sbom.json" --license-sbom "$DIST/sbom.json" \
  --scan-report "$DIST/image-scan-report.json" --cve-findings "$DIST/cve-findings.json" \
  --bundle-dir "$DIST/offline-bundle" --defects "$work/defects-open.json" \
  --trust-anchor "$ANCHOR" --now "$NOW" >/dev/null 2>&1; then
  fail "open P1 defect must block release readiness"
fi

echo "== negative: paged defect collection finds older open P1 on a later tracker page =="
mkdir -p "$work/defects-bin" "$work/defects-pages"
cat > "$work/defects-bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
out=""; url=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -H|--max-time) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
[ -n "$out" ] || { echo "curl stub: missing -o" >&2; exit 22; }
page="$(printf '%s' "$url" | sed -n 's/.*[?&]page=\([0-9][0-9]*\).*/\1/p')"
page="${page:-1}"
if [ "${DEFECTS_STUB_FAIL_PAGE:-}" = "$page" ]; then
  echo "curl stub: simulated failure on page $page" >&2
  exit 7
fi
src="${DEFECTS_STUB_DIR:?DEFECTS_STUB_DIR required}/page-${page}.json"
if [ -f "$src" ]; then cp "$src" "$out"; else printf '[]\n' > "$out"; fi
EOF
chmod +x "$work/defects-bin/curl"
# Page 1 is full of closed/filler issues (a capped first page); the open P1 is
# only on page 2, so a single-page reader would wrongly report no open defects.
jq -n '[range(0; 50) | {number: (100 + .), title: "filler", state: "closed", labels: ["P2"]}]' > "$work/defects-pages/page-1.json"
printf '[{"number":7,"title":"older blocker","state":"open","labels":[{"name":"priority/P1"}]}]\n' > "$work/defects-pages/page-2.json"
printf '[]\n' > "$work/defects-pages/page-3.json"
PATH="$work/defects-bin:$PATH" DEFECTS_STUB_DIR="$work/defects-pages" \
  DEFECT_TRACKER_API="http://tracker.invalid" DEFECT_TRACKER_TOKEN=fixture-token \
  DEFECT_TRACKER_REPO="org/repo" DEFECTS_NOW="$NOW" \
  bash platform/distribution/scripts/collect-defects.sh --out "$work/defects-paged.json"
jq -e '.defects[] | select(.id == "7" and .priority == "P1" and .status == "open")' "$work/defects-paged.json" >/dev/null \
  || fail "paged defect collection missed the page-2 open P1"
if bash platform/distribution/scripts/release-readiness.sh --repo-root "$repo_root" --mode release \
  --sbom "$DIST/sbom.json" --license-sbom "$DIST/sbom.json" \
  --scan-report "$DIST/image-scan-report.json" --cve-findings "$DIST/cve-findings.json" \
  --bundle-dir "$DIST/offline-bundle" --defects "$work/defects-paged.json" \
  --trust-anchor "$ANCHOR" --now "$NOW" >/dev/null 2>&1; then
  fail "open P1 on a later tracker page must block release readiness"
fi
if PATH="$work/defects-bin:$PATH" DEFECTS_STUB_DIR="$work/defects-pages" DEFECTS_STUB_FAIL_PAGE=2 \
  DEFECT_TRACKER_API="http://tracker.invalid" DEFECT_TRACKER_TOKEN=fixture-token \
  DEFECT_TRACKER_REPO="org/repo" DEFECTS_NOW="$NOW" \
  bash platform/distribution/scripts/collect-defects.sh --out "$work/defects-truncated.json" >/dev/null 2>&1; then
  fail "collect-defects must fail closed when a later tracker page cannot be fetched"
fi
[ ! -f "$work/defects-truncated.json" ] || fail "truncated defect collection must not write a partial ledger"

echo "== scheduled refresh workflow input resolution =="
sched_wf="$repo_root/.gitea/workflows/scheduled-refresh.yml"
wf_bundle_default="$(sed -n 's/^[[:space:]]*DEFAULT_BUNDLE_DIR:[[:space:]]*//p' "$sched_wf" | head -n 1)"
wf_mirror_default="$(sed -n 's/^[[:space:]]*DEFAULT_VULN_DB_MIRROR:[[:space:]]*//p' "$sched_wf" | head -n 1)"
[ -n "$wf_bundle_default" ] || fail "scheduled workflow missing DEFAULT_BUNDLE_DIR default"
[ -n "$wf_mirror_default" ] || fail "scheduled workflow missing DEFAULT_VULN_DB_MIRROR default"
resolved="$(env -u BUNDLE_DIR -u VULN_DB_MIRROR \
  DEFAULT_BUNDLE_DIR="$wf_bundle_default" DEFAULT_VULN_DB_MIRROR="$wf_mirror_default" \
  bash platform/distribution/scripts/scheduled-refresh.sh --schedule security --print-inputs)"
printf '%s\n' "$resolved" | grep -qx "bundle=$wf_bundle_default" || fail "scheduled refresh did not resolve the workflow BUNDLE_DIR default: $resolved"
printf '%s\n' "$resolved" | grep -qx "mirror=$wf_mirror_default" || fail "scheduled refresh did not resolve the workflow VULN_DB_MIRROR default: $resolved"
out="$(env -u REFRESH_SCHEDULE -u BUNDLE_DIR -u VULN_DB_MIRROR \
  BUNDLE_DIR="$DIST/offline-bundle" VULN_DB_MIRROR="$work/mirror" \
  DEFAULT_BUNDLE_DIR="$wf_bundle_default" DEFAULT_VULN_DB_MIRROR="$wf_mirror_default" \
  RELEASE_SIGNING_KEY_FILE="$work/keys/artifact.key" RELEASE_SIGNING_KEY_ID="fixture-artifact-key" \
  RELEASE_TRUST_ANCHOR="$ANCHOR" \
  bash platform/distribution/scripts/scheduled-refresh.sh --schedule security --now "$NOW")"
printf '%s\n' "$out" | grep -q '"result": "unchanged"' \
  || fail "scheduled refresh with workflow-bound vars failed: $out"

echo "== negative: publish fails (not skips) when required tools are missing =="
if env -u PATH PATH="/usr/bin:/bin" bash platform/distribution/scripts/publish.sh \
  --execute --version "$VERSION" --repository registry.local/platform/operator-core \
  --index-digest "$(jq -r .indexDigest "$DIST/build/image-build.json")" \
  --image-archive "$DIST/build/images/operator-core.tar" \
  --images-file "$DIST/build/bundle-images.yaml" --image-archives-dir "$DIST/build/images" \
  --sbom "$DIST/sbom.json" --signature "$DIST/image-signature.json" \
  --provenance "$DIST/image-provenance.json" --checksums "$DIST/checksums.txt" \
  --checksums-signature "$DIST/checksums.sig.json" >/dev/null 2>&1; then
  fail "publish must fail when skopeo/helm/oras are missing"
fi

echo "workflow-dryrun passed"
