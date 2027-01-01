#!/usr/bin/env bash
# Contract 28 release manifest composer (U15 single final writer).
# Validates U1 phase-1 build inputs and generated manifest digests, verifies
# the built image version/digest/tag/commit, SBOM, image signature and OLM
# bundle, then writes the complete Contract 28 release manifest.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

anchor="${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}"
extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --u1-inputs "$@"; then extra+=(--u1-inputs "$repo_root/config/build/build-inputs.yaml"); fi
if ! has_flag --olm-dir "$@"; then extra+=(--olm-dir "$repo_root/config/olm"); fi
if ! has_flag --trust-anchor "$@"; then extra+=(--trust-anchor "$anchor"); fi
run_distctl manifest compose "${extra[@]}" "$@"
