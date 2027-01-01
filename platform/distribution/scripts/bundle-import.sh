#!/usr/bin/env bash
# Offline bundle import: validates checksums, trust-anchor signature, SBOM,
# image signature, OLM and vuln-db, then copies into the air-gapped mirror
# target. Always offline; --offline is mandatory and no network fetch occurs.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

if ! has_flag --offline "$@"; then
  echo "bundle-import.sh is offline-only: --offline is required" >&2
  exit 2
fi
extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --trust-anchor "$@"; then
  extra+=(--trust-anchor "${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}")
fi
run_distctl bundle import "${extra[@]}" "$@"
