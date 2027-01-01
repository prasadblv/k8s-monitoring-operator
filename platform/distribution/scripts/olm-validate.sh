#!/usr/bin/env bash
# Validate OLM CSV / prerequisites / bundle metadata / owned CRDs before
# publish and optionally run operator-sdk scorecard (--scorecard; errors when
# scorecard fails; when the tool is absent it is reported as skipped, and
# --require-scorecard fails instead).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --olm-dir "$@"; then extra+=(--olm-dir "$repo_root/config/olm"); fi
if ! has_flag --crd-dir "$@"; then extra+=(--crd-dir "$repo_root/config/crd/bases"); fi
if [ -n "${OLM_SCORECARD_BIN:-}" ] && ! has_flag --scorecard-bin "$@"; then
  extra+=(--scorecard-bin "$OLM_SCORECARD_BIN")
fi
run_distctl olm validate "${extra[@]}" "$@"
