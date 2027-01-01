#!/usr/bin/env bash
# Offline packaging integration test entry point (make package-test-offline).
# Runs the network-blocked bundle import and refresh path tests.
set -euo pipefail
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist_dir="$(cd "$script_dir/.." && pwd)"
exec bash "$dist_dir/scripts/test-offline.sh" "$@"
