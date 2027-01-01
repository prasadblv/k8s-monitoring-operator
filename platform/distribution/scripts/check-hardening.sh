#!/usr/bin/env bash
# Assert hardened securityContext defaults, no privileged containers, no
# latest tags and digest-pinned images in generated manifests, Helm chart and
# OLM CSV.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
run_distctl hardening check "${extra[@]}" "$@"
