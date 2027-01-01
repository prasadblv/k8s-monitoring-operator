#!/usr/bin/env bash
# Scan packaged manifests/values/metadata for forbidden `latest` image tags.
# With no path arguments defaults to <repo>/config.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

if [ "$#" -eq 0 ]; then
  set -- "$repo_root/config"
fi
args=()
for p in "$@"; do
  args+=(--path "$p")
done
run_distctl nolatest check "${args[@]}"
