#!/usr/bin/env bash
# Validate required release docs, SECURITY.md disclosure channel + 7/30 day
# patch targets and traceability JSON.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
run_distctl docs check "${extra[@]}" "$@"
