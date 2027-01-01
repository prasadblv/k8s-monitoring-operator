#!/usr/bin/env bash
# Network-blocked offline bundle import + refresh integration test.
# Uses only local filesystem paths, ephemeral fixture keys and unreachable
# proxy settings to prove zero outbound fetch during import/refresh.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

work="$(mktemp -d "$dist_dir/.offline-test.XXXXXX")"
trap 'rm -rf "$work"' EXIT
NOW="2027-01-01T00:00:00Z"
PUB="2026-12-31T00:00:00Z"
COMMIT="0123456789abcdef0123456789abcdef01234567"
VERSION="0.1.0-alpha.1"
export HTTP_PROXY=http://127.0.0.1:1
export HTTPS_PROXY=http://127.0.0.1:1
export NO_PROXY=
export VULN_DB_MIRROR="$work/mirror"

run_distctl keygen trust-fixture --out-dir "$work/keys" >/dev/null
run_distctl fixture vuln-db-mirror --out "$work/mirror" --published-at "$PUB"
bash "$script_dir/build-multiarch.sh" --version "$VERSION" --commit "$COMMIT" --out-dir "$work/build" --dry-run >/dev/null
INDEX="$(jq -r .indexDigest "$work/build/image-build.json")"
AMD="$(jq -r '.platforms["linux/amd64"]' "$work/build/image-build.json")"
ARM="$(jq -r '.platforms["linux/arm64"]' "$work/build/image-build.json")"
REPO="$(jq -r .repository "$work/build/image-build.json")"
bash "$script_dir/sbom.sh" --image-build "$work/build/image-build.json" --out "$work/sbom.json" --now "$NOW" >/dev/null
SDIG="sha256:$(shasum -a 256 "$work/sbom.json" | awk '{print $1}')"
bash "$script_dir/sign.sh" image --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key \
  --repository "$REPO" --index-digest "$INDEX" --version "$VERSION" --commit "$COMMIT" \
  --sbom-ref "oci://$REPO-sbom@$SDIG" --sbom-digest "$SDIG" \
  --platform "linux/amd64=$AMD" --platform "linux/arm64=$ARM" \
  --out "$work/image-signature.json" --provenance-out "$work/provenance.json" --now "$NOW" >/dev/null
bash "$script_dir/fetch-vuln-db.sh" --mirror "$work/mirror" --out "$work/vuln-db" --now "$PUB" >/dev/null
RELEASE_TRUST_ANCHOR="$work/keys/trusted-signers.yaml" bash "$script_dir/bundle.sh" \
  --version "$VERSION" --commit "$COMMIT" --repository "$REPO" --index-digest "$INDEX" \
  --platform "linux/amd64=$AMD" --platform "linux/arm64=$ARM" \
  --sbom "$work/sbom.json" --image-signature "$work/image-signature.json" \
  --image-provenance "$work/provenance.json" \
  --images-file "$work/build/bundle-images.yaml" --image-archives-dir "$work/build/images" \
  --vuln-db-dir "$work/vuln-db" --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key \
  --trust-anchor "$work/keys/trusted-signers.yaml" --out "$work/bundle" --now "$NOW" >/dev/null

fail() { echo "FAIL: $*" >&2; exit 1; }

echo "== offline import with network blocked (unreachable proxies) =="
bash "$script_dir/bundle-import.sh" --offline --bundle "$work/bundle" --target "$work/imported" \
  --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" > "$work/import-report.json"
grep -q '"networkFetches": 0' "$work/import-report.json" || fail "import attempted a network fetch"
grep -q '"offline": true' "$work/import-report.json" || fail "import not marked offline"
[ -f "$work/imported/olm/csv.yaml" ] || fail "imported bundle missing OLM csv"
[ -f "$work/imported/docs/SECURITY.md" ] || fail "imported bundle missing SECURITY.md"
[ -f "$work/imported/docs/release-notes.md" ] || fail "imported bundle missing release notes"
echo "offline import passed"

echo "== import without --offline is refused =="
if bash "$script_dir/bundle-import.sh" --bundle "$work/bundle" --target "$work/imported2" \
  --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" >/dev/null 2>&1; then
  fail "import without --offline should be refused"
fi
echo "offline-only enforcement passed"

echo "== signature/checksum failure rejects import and preserves target =="
mkdir -p "$work/existing-target"
echo "keep-me" > "$work/existing-target/marker.txt"
cp -R "$work/bundle" "$work/bundle-bad"
printf 'x' >> "$work/bundle-bad/checksums.txt"
if bash "$script_dir/bundle-import.sh" --offline --bundle "$work/bundle-bad" --target "$work/existing-target" \
  --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" >/dev/null 2>&1; then
  fail "tampered checksums should reject import"
fi
[ -f "$work/existing-target/marker.txt" ] || fail "failed import clobbered existing target"
echo "tamper rejection preserved target"

echo "== missing/invalid/stale vuln-db mirror fails closed, bundle unchanged =="
before="$(shasum -a 256 "$work/bundle/checksums.txt" | awk '{print $1}')"
if bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/missing-mirror" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW" >/dev/null 2>&1; then
  fail "missing mirror should fail refresh"
fi
cp -R "$work/mirror" "$work/mirror-bad"
printf 'tampered' >> "$work/mirror-bad/trivy/trivy.db"
if bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror-bad" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW" >/dev/null 2>&1; then
  fail "invalid mirror DB checksum should fail refresh"
fi
run_distctl fixture vuln-db-mirror --out "$work/mirror-stale" --published-at "2026-12-01T00:00:00Z" >/dev/null
if bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror-stale" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW" >/dev/null 2>&1; then
  fail "stale DB mirror should fail security refresh"
fi
after="$(shasum -a 256 "$work/bundle/checksums.txt" | awk '{print $1}')"
[ "$before" = "$after" ] || fail "failed refresh modified the existing bundle"
echo "fail-closed refresh passed"

echo "== offline refresh path: idempotent then updated =="
out="$(bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW")"
echo "$out" | grep -q '"result": "unchanged"' || fail "repeat refresh should be idempotent"
run_distctl fixture vuln-db-mirror --out "$work/mirror-new" --published-at "2026-12-31T06:00:00Z" --trivy-version "2026.12.31.2" >/dev/null
out="$(bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror-new" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW")"
echo "$out" | grep -q '"result": "updated"' || fail "changed DB should update bundle"
bash "$script_dir/bundle.sh" verify --dir "$work/bundle" --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" >/dev/null
out="$(bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror-new" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW")"
echo "$out" | grep -q '"result": "unchanged"' || fail "second refresh after update should be idempotent"
echo "offline refresh path passed"

echo "package-test-offline passed"
