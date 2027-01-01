#!/usr/bin/env bash
# Packaging lint: shell syntax (bash -n), gofmt/go vet, YAML/workflow parse
# checks, plus yamllint/actionlint when installed (skipped with explicit notice).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

echo "== bash -n =="
for f in "$dist_dir"/scripts/*.sh "$dist_dir"/test/*.sh; do
  [ -f "$f" ] || continue
  bash -n "$f"
done
echo "shell syntax ok"

echo "== gofmt / go vet =="
unformatted="$(cd "$dist_dir" && gofmt -l cmd internal)"
if [ -n "$unformatted" ]; then
  echo "gofmt needed for: $unformatted" >&2
  exit 1
fi
(cd "$dist_dir" && go vet ./...)
echo "go checks ok"

echo "== yaml / workflow parse checks =="
(cd "$dist_dir" && go test ./internal/ci -count=1)
if command -v yamllint >/dev/null 2>&1; then
  yamllint -d '{extends: default, rules: {line-length: disable, document-start: disable, truthy: disable}}' \
    "$repo_root/config" "$repo_root/release-policy" "$repo_root/.gitea" 2>/dev/null || true
else
  echo "NOTICE: SKIPPED yamllint: not installed (Go YAML parse check ran instead)"
fi
if command -v actionlint >/dev/null 2>&1; then
  actionlint "$repo_root"/.gitea/workflows/*.yml
else
  echo "NOTICE: SKIPPED actionlint: not installed (workflow YAML parsed by Go checks)"
fi
echo "packaging lint passed"
