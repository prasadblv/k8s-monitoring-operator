#!/usr/bin/env bash
# Render/validate the U1 -> U15 Contract 28 build manifest references.
# SBOM/signature/provenance and OLM bundle refs are supplied by U15; this hook
# verifies U1-provided fields are present and pinned (no latest tags).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
manifest="$repo_root/config/build/manifest-refs.yaml"
[ -f "$manifest" ] || { echo "missing build manifest refs: $manifest" >&2; exit 1; }

if grep -q 'latest' "$manifest"; then
  echo "build manifest must not contain a latest tag" >&2
  exit 1
fi
for field in repository digest version sbomRef signatureRef crdManifestsRef rbacManifestsRef webhookManifestsRef license; do
  if ! grep -q "^$field:" "$manifest"; then
    echo "build manifest missing field: $field" >&2
    exit 1
  fi
done
if ! grep -q '^license: Apache-2.0$' "$manifest"; then
  echo "license must be Apache-2.0" >&2
  exit 1
fi
echo "build manifest check passed"
