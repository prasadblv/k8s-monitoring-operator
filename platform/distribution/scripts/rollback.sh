#!/usr/bin/env bash
# Rollback to a previous immutable signed semver bundle. Never rewrites tags
# and never selects `latest`. Verifies the previous bundle against the pinned
# trust anchor before pointing `current` at it.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

store=""
to=""
dry_run=0
anchor="${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --bundle-store) store="$2"; shift 2 ;;
    --to) to="$2"; shift 2 ;;
    --dry-run) dry_run=1; shift ;;
    --trust-anchor) anchor="$2"; shift 2 ;;
    *) echo "unknown rollback flag: $1" >&2; exit 2 ;;
  esac
done
if [ -z "$store" ] || [ -z "$to" ]; then
  echo "usage: rollback.sh --bundle-store DIR --to vMAJOR.MINOR.PATCH [--dry-run]" >&2
  exit 2
fi
if [ "$to" = "latest" ] || ! [[ "$to" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "rollback target '$to' must be a signed semver version tag (vMAJOR.MINOR.PATCH); latest is forbidden" >&2
  exit 2
fi
target="$store/$to"
if [ ! -d "$target" ]; then
  echo "rollback target bundle not found: $target" >&2
  exit 1
fi
# Verify signature/checksums against the pre-pinned trust anchor. Allow an old
# bundle's DB snapshot to be stale (integrity is what rollback must prove).
run_distctl bundle validate \
  --dir "$target" --trust-anchor "$anchor" --expected-version "${to#v}" \
  --max-vuln-age 87600h

if [ "$dry_run" -eq 1 ]; then
  echo "DRY-RUN rollback plan: point $store/current -> $target (verified signed immutable bundle; no tags rewritten)"
  exit 0
fi
ln -sfn "$target" "$store/current"
echo "rolled back $store/current -> $target (no tag rewrite; previous artifacts remain immutable)"
