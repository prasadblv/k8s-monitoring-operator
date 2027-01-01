#!/usr/bin/env bash
# Run packaging pipeline gates (PR or release). Any blocking failure exits
# non-zero. In release mode a missing mandatory artifact (SBOM, image scan
# report, CVE findings, offline bundle) is a failed blocking gate, never a
# skipped one, and any skipped blocking gate blocks the release result.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --trust-anchor "$@"; then
  extra+=(--trust-anchor "${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}")
fi
run_distctl gates run "${extra[@]}" "$@"
