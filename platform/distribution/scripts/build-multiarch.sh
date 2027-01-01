#!/usr/bin/env bash
# Build the multi-arch operator image index (linux/amd64 + linux/arm64).
# Real builds require docker buildx; --dry-run writes synthetic fixture
# archives/metadata for offline tests and CI dry-runs (never a release).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --images-file "$@"; then extra+=(--images-file "$repo_root/config/build/bundle-images.yaml"); fi
# A real release build never silently skips a missing container toolchain; only
# an explicit local override may request the skip notice.
if [ "${BUILD_ALLOW_SKIP_MISSING_TOOLS:-0}" = "1" ] && ! has_flag --allow-skip-missing-tools "$@"; then
  extra+=(--allow-skip-missing-tools)
fi
run_distctl build-multiarch "${extra[@]}" "$@"
