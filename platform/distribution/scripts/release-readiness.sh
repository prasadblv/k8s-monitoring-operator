#!/usr/bin/env bash
# Release readiness checklist: blocking gates green, docs/SECURITY.md present,
# CVE patch-response check passes, previous-minor upgrade fixture present and
# no open P0/P1 defects.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

mode="release"
defects=""
upgrade_fixture="$repo_root/platform/operator/test/e2e/fixtures/upgrade/previous-minor.yaml"
gate_args=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --mode) mode="$2"; shift 2 ;;
    --defects) defects="$2"; shift 2 ;;
    --upgrade-fixture) upgrade_fixture="$2"; shift 2 ;;
    *) gate_args+=("$1"); shift ;;
  esac
done

if [ "$mode" = "release" ] && [ -z "$defects" ]; then
  echo "release readiness requires --defects <defects.json> in release mode (produce it with collect-defects.sh)" >&2
  exit 2
fi

echo "== release readiness: pipeline gates ($mode) =="
bash "$script_dir/release-gates.sh" --mode "$mode" "${gate_args[@]}"

echo "== release readiness: docs and SECURITY.md =="
bash "$script_dir/check-docs.sh"

echo "== release readiness: previous-minor upgrade fixture =="
if [ ! -f "$upgrade_fixture" ]; then
  echo "missing previous-minor upgrade fixture: $upgrade_fixture" >&2
  exit 1
fi
echo "upgrade fixture present: $upgrade_fixture"

if [ -n "$defects" ]; then
  echo "== release readiness: open P0/P1 defects =="
  if [ ! -f "$defects" ]; then
    echo "defects file not found: $defects" >&2
    exit 1
  fi
  if command -v jq >/dev/null 2>&1; then
    open_count="$(jq '[.defects[]? | select((.status // "open") != "closed" and (.priority == "P0" or .priority == "P1"))] | length' "$defects")"
  else
    open_count="$(grep -cE '"priority"[[:space:]]*:[[:space:]]*"P[01]"' "$defects" || true)"
  fi
  if [ "${open_count:-0}" -gt 0 ]; then
    echo "release blocked: ${open_count} open P0/P1 defect(s) in $defects" >&2
    exit 1
  fi
  echo "no open P0/P1 defects"
fi

echo "release readiness checks passed"
