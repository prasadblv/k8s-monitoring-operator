#!/usr/bin/env bash
# Generate (or validate) a CycloneDX SBOM for the operator image index, Helm
# chart, manifests and Go dependencies.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

if [ "${1:-}" = "validate" ]; then
  shift
  exec_args=(sbom validate)
  if ! has_flag --file "$@"; then
    echo "sbom.sh validate requires --file <sbom.json>" >&2
    exit 2
  fi
  run_distctl "${exec_args[@]}" "$@"
  exit 0
fi

if ! has_flag --out "$@"; then
  args=(--out "$dist_dir/dist/sbom.json" "$@")
else
  args=("$@")
fi
run_distctl sbom generate --repo-root "$repo_root" "${args[@]}"
