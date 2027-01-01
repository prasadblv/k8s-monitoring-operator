#!/usr/bin/env bash
# OLM bundle/CSV validation hook (Contract 28, U1 -> U15).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
csv="$repo_root/config/olm/csv.yaml"
[ -f "$csv" ] || { echo "missing OLM CSV: $csv" >&2; exit 1; }

required=(
  'monitoring.platform.io'
  'Apache-2.0'
  'operator-core'
  'replaces'
  'alm-examples'
)
for needle in "${required[@]}"; do
  if ! grep -q -- "$needle" "$csv"; then
    echo "OLM CSV missing required content: $needle" >&2
    exit 1
  fi
done
echo "OLM CSV validation hook passed"
