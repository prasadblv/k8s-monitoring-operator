#!/usr/bin/env bash
# Verifies the shipped packaging policy/configuration and exercises generated
# fixtures end to end with an ephemeral trust anchor: CycloneDX SBOM structure,
# trusted-signers acceptance/rejection, Contract 28 composition, offline bundle
# checksum/index completeness, tamper detection, offline import and refresh.
# Nothing here touches the network or production keys.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

work="$(mktemp -d "$dist_dir/.verify.XXXXXX")"
trap 'rm -rf "$work"' EXIT
NOW="2027-01-01T00:00:00Z"
PUB="2026-12-31T00:00:00Z"
COMMIT="0123456789abcdef0123456789abcdef01234567"
VERSION="0.1.0-alpha.1"

echo "== shipped trust anchor and repository policy checks =="
run_distctl verify trust --file "$repo_root/release-policy/trusted-signers.yaml"
bash "$script_dir/check-hardening.sh"
bash "$script_dir/check-no-latest.sh"
bash "$script_dir/license-gate.sh"
bash "$script_dir/olm-validate.sh"

echo "== ephemeral fixture generation (fixture key, offline mirror, dry-run build) =="
run_distctl keygen trust-fixture --out-dir "$work/keys" >/dev/null
run_distctl fixture vuln-db-mirror --out "$work/mirror" --published-at "$PUB"
bash "$script_dir/build-multiarch.sh" --version "$VERSION" --commit "$COMMIT" --out-dir "$work/build" --dry-run

INDEX="$(jq -r .indexDigest "$work/build/image-build.json")"
AMD="$(jq -r '.platforms["linux/amd64"]' "$work/build/image-build.json")"
ARM="$(jq -r '.platforms["linux/arm64"]' "$work/build/image-build.json")"
REPO="$(jq -r .repository "$work/build/image-build.json")"

echo "== SBOM fixture generation and validation =="
bash "$script_dir/sbom.sh" --image-build "$work/build/image-build.json" --out "$work/sbom.json" --now "$NOW"
run_distctl sbom validate --file "$work/sbom.json" --repository "$REPO" --index-digest "$INDEX" --version "$VERSION"
SBOM_DIGEST="sha256:$(shasum -a 256 "$work/sbom.json" | awk '{print $1}')"

echo "== signature accept/reject fixtures =="
bash "$script_dir/sign.sh" image \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key \
  --repository "$REPO" --index-digest "$INDEX" --version "$VERSION" --commit "$COMMIT" \
  --sbom-ref "oci://$REPO-sbom@$SBOM_DIGEST" --sbom-digest "$SBOM_DIGEST" \
  --platform "linux/amd64=$AMD" --platform "linux/arm64=$ARM" \
  --out "$work/image-signature.json" --provenance-out "$work/provenance.json" --now "$NOW"
bash "$script_dir/verify-signature.sh" --trust-anchor "$work/keys/trusted-signers.yaml" \
  --signature "$work/image-signature.json" --repository "$REPO" --digest "$INDEX"
if bash "$script_dir/verify-signature.sh" --trust-anchor "$work/keys/trusted-signers.yaml" \
  --signature "$work/image-signature.json" --repository "$REPO" --digest "sha256:$(printf 'a%.0s' $(seq 1 64))" >/dev/null 2>&1; then
  echo "expected signature verification to reject wrong digest" >&2
  exit 1
fi
if bash "$script_dir/verify-signature.sh" --trust-anchor "$repo_root/release-policy/trusted-signers.yaml" \
  --signature "$work/image-signature.json" --repository "$REPO" --digest "$INDEX" >/dev/null 2>&1; then
  echo "expected signature verification to reject fixture key against shipped trust anchor" >&2
  exit 1
fi
echo "signature accept/reject checks passed"

echo "== Contract 28 release manifest composition =="
bash "$script_dir/compose-release-manifest.sh" \
  --u1-inputs "$repo_root/config/build/build-inputs.yaml" \
  --image "$work/build/image-build.json" --sbom "$work/sbom.json" \
  --signature "$work/image-signature.json" --trust-anchor "$work/keys/trusted-signers.yaml" \
  --out "$work/release-manifest.yaml"
run_distctl manifest validate --file "$work/release-manifest.yaml"

echo "== vulnerability DB fetch and offline bundle assembly =="
bash "$script_dir/fetch-vuln-db.sh" --mirror "$work/mirror" --out "$work/vuln-db" --now "$PUB"
RELEASE_TRUST_ANCHOR="$work/keys/trusted-signers.yaml" bash "$script_dir/bundle.sh" \
  --version "$VERSION" --commit "$COMMIT" --repository "$REPO" --index-digest "$INDEX" \
  --platform "linux/amd64=$AMD" --platform "linux/arm64=$ARM" \
  --sbom "$work/sbom.json" --image-signature "$work/image-signature.json" \
  --image-provenance "$work/provenance.json" \
  --images-file "$work/build/bundle-images.yaml" --image-archives-dir "$work/build/images" \
  --vuln-db-dir "$work/vuln-db" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key \
  --trust-anchor "$work/keys/trusted-signers.yaml" --out "$work/bundle" --now "$NOW"
bash "$script_dir/bundle.sh" verify --dir "$work/bundle" --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW"

# Checksum/index completeness assertions.
grep -q 'bundle-index.json' "$work/bundle/checksums.txt"
grep -q 'vuln-db/index.json' "$work/bundle/checksums.txt"
grep -q 'images/images.json' "$work/bundle/checksums.txt"
grep -q 'olm/csv.yaml' "$work/bundle/checksums.txt"
[ -f "$work/bundle/docs/release/checksums.txt" ]
[ -f "$work/bundle/docs/release/sbom.json" ]
[ -f "$work/bundle/docs/release/provenance.json" ]
[ -f "$work/bundle/docs/SECURITY.md" ]

echo "== tampered bundle rejected =="
cp -R "$work/bundle" "$work/bundle-tampered"
printf '\ntampered\n' >> "$work/bundle-tampered/docs/release-notes.md"
if bash "$script_dir/bundle.sh" verify --dir "$work/bundle-tampered" --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" >/dev/null 2>&1; then
  echo "expected tampered bundle to fail validation" >&2
  exit 1
fi
if bash "$script_dir/bundle.sh" verify --dir "$work/bundle" --trust-anchor "$repo_root/release-policy/trusted-signers.yaml" --now "$NOW" >/dev/null 2>&1; then
  echo "expected untrusted trust anchor to reject fixture bundle" >&2
  exit 1
fi
echo "tamper/trust rejection checks passed"

echo "== offline import and idempotent refresh =="
HTTP_PROXY=http://127.0.0.1:1 HTTPS_PROXY=http://127.0.0.1:1 NO_PROXY= \
  bash "$script_dir/bundle-import.sh" --offline --bundle "$work/bundle" --target "$work/imported" \
  --trust-anchor "$work/keys/trusted-signers.yaml" --now "$NOW" > "$work/import-report.json"
grep -q '"networkFetches": 0' "$work/import-report.json"
grep -q '"checksumsVerified": true' "$work/import-report.json"
grep -q '"signatureVerified": true' "$work/import-report.json"
[ -f "$work/imported/vuln-db/index.json" ]
[ -f "$work/imported/images/images.json" ]

refresh_out="$(bash "$script_dir/refresh-bundle.sh" --bundle "$work/bundle" --mirror "$work/mirror" \
  --schedule security --trust-anchor "$work/keys/trusted-signers.yaml" \
  --key-file "$work/keys/artifact.key" --key-id fixture-artifact-key --now "$NOW")"
echo "$refresh_out" | grep -q '"result": "unchanged"'

echo "package-verify passed"
