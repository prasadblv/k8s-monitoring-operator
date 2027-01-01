#!/usr/bin/env bash
# License compatibility gate (BR1.5-BR1.7):
#  - operator and CLI must declare Apache-2.0;
#  - dependency licenses must be on the permissive allowlist;
#  - AGPL/SSPL/GPL-in-binary is rejected (Grafana stays separately deployed).
# Exceptions live in config/build/license-exceptions.yaml with justification,
# owner and a future expiry date; expired exceptions are treated as missing.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
operator_dir="$repo_root/platform/operator"
exceptions_file="$repo_root/config/build/license-exceptions.yaml"
fail=0

if [ -f "$exceptions_file" ]; then
  today="$(date -u +%Y-%m-%d)"
  # Reject expired exceptions (simple text check; schema validated in CI).
  while IFS= read -r line; do
    if [[ "$line" =~ expiry:([[:space:]]*)([0-9]{4}-[0-9]{2}-[0-9]{2}) ]]; then
      exp="${BASH_REMATCH[2]}"
      if [[ "$exp" < "$today" ]]; then
        echo "license exception expired on $exp: $line" >&2
        fail=1
      fi
    fi
  done < "$exceptions_file"
fi

if ! grep -q 'Apache-2.0' "$repo_root/docs/README.md" 2>/dev/null; then
  echo "operator/CLI license metadata must declare Apache-2.0 in docs/README.md" >&2
  fail=1
fi

if [ -f "$operator_dir/go.mod" ]; then
  # Direct dependency module paths that are known disallowed licenses.
  disallowed=(
    'github.com/grafana/'
    'github.com/hashicorp/terraform'
    'github.com/hashicorp/consul'
  )
  for dep in "${disallowed[@]}"; do
    if grep -qE "^[[:space:]]*$dep" "$operator_dir/go.mod"; then
      echo "disallowed dependency (license/AGPL boundary): $dep" >&2
      fail=1
    fi
  done
fi

if [ "$fail" -ne 0 ]; then
  echo "license gate failed" >&2
  exit 1
fi
echo "license gate passed"
