#!/usr/bin/env bash
# Air-gapped install check: every image referenced by the installation
# manifests and the offline bundle fixture must resolve from the local mirror.
# No external registry reference (docker.io, ghcr.io, quay.io, gcr.io, public
# ecr) is permitted in runtime manifests; no network fetch occurs at install.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$script_dir/../../../.." && pwd)"
fixtures="$script_dir/fixtures/offline-bundle/images.txt"

images="$(grep -rhoE 'image:[[:space:]]*[^[:space:]]+' \
  "$repo_root/config/manager/manager.yaml" \
  "$repo_root/config/olm/csv.yaml" \
  "$repo_root/config/helm/operator-core/values.yaml" 2>/dev/null \
  | sed -E 's/^image:[[:space:]]*//' | tr -d '"' || true)"
images="$(printf '%s\n' "$images" | sed -E '/^repository:/s/^repository:[[:space:]]*//p' || true)"

fail=0
for img in $images; do
  case "$img" in
    *"@sha256:"*)
      base="${img%@*}"
      ;;
    *)
      base="${img%%:*}"
      ;;
  esac
  if printf '%s\n' "$img" | grep -qE '^(docker\.io|index\.docker\.io|ghcr\.io|quay\.io|gcr\.io|public\.ecr\.aws)/'; then
    echo "external registry reference found in manifests: $img" >&2
    fail=1
  fi
  if ! grep -qE "^${base//./\\.}" "$fixtures"; then
    echo "manifest image not present in offline bundle fixture: $img" >&2
    fail=1
  fi
done

# Offline bundle must include the operator image and must not contain 'latest'.
if ! grep -q '^registry.local/platform/operator-core' "$fixtures"; then
  echo "offline bundle fixture is missing the operator image" >&2
  fail=1
fi
if grep -q ':latest' "$fixtures" "$repo_root/config/manager/manager.yaml"; then
  echo "latest tag found in offline bundle or manifests" >&2
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  echo "air-gapped install check failed" >&2
  exit 1
fi
echo "air-gapped install check passed"
