#!/usr/bin/env bash
# Fetch pinned scanner DB artifacts from the configured offline mirror,
# validate checksums + index schema + freshness, and atomically install
# vuln-db/index.json with trivy/ and grype/ subdirectories.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --mirror "$@" && [ -n "${VULN_DB_MIRROR:-}" ]; then
  extra+=(--mirror "$VULN_DB_MIRROR")
fi
if ! has_flag --out "$@" && [ -n "${VULN_DB_OUT:-}" ]; then
  extra+=(--out "$VULN_DB_OUT")
fi
if ! has_flag --max-age "$@" && [ -n "${VULN_DB_MAX_AGE:-}" ]; then
  extra+=(--max-age "$VULN_DB_MAX_AGE")
fi
if ! has_flag --scanners "$@"; then extra+=(--scanners "trivy,grype"); fi
run_distctl vulndb fetch "${extra[@]}" "$@"
