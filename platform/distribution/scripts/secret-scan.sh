#!/usr/bin/env bash
# Secret scan over repository sources, manifests and scripts. Any finding
# blocks merge/release.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
run_distctl secret-scan "${extra[@]}" "$@"
