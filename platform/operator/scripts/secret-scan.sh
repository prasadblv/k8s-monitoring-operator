#!/usr/bin/env bash
# Lightweight secret scan over committed sources and manifests.
# CI also runs a full secret scanner with an offline-updatable ruleset.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../" && pwd)"
fail=0

patterns=(
  'AKIA[0-9A-Z]{16}'
  '-----BEGIN [A-Z ]*PRIVATE KEY-----'
  '(?i)(password|passwd|secret|api[_-]?key|token)\s*[:=]\s*["'"'"'][^"'"'"']{8,}'
)

files=()
while IFS= read -r -d '' f; do files+=("$f"); done < <(
  find "$repo_root/platform" "$repo_root/config" "$repo_root/docs" \
    -type f \( -name '*.go' -o -name '*.yaml' -o -name '*.yml' -o -name '*.sh' -o -name '*.md' -o -name 'Dockerfile' \) \
    -not -path '*/zz_generated.*' -not -path '*/go.sum' -not -name '*_test.go' \
    -print0
)

for pattern in "${patterns[@]}"; do
  for file in "${files[@]}"; do
    if grep -En -- "$pattern" "$file" >/dev/null 2>&1; then
      echo "secret scan finding: pattern '$pattern' matched in ${file#$repo_root/}" >&2
      fail=1
    fi
  done
done

if [ "$fail" -ne 0 ]; then
  echo "secret scan failed" >&2
  exit 1
fi
echo "secret scan passed"
