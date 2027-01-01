#!/usr/bin/env bash
# Scheduled offline bundle refresh entry point (weekly security / monthly
# general, owner U15 Release). Resolves its inputs from repository/CI
# variables with documented defaults, then runs refresh-bundle.sh:
#
#   BUNDLE_DIR      bundle directory to refresh
#                   (repo/CI variable; default /srv/offline-mirrors/bundle)
#   VULN_DB_MIRROR  offline vulnerability DB mirror directory
#                   (repo/CI variable; default /srv/offline-mirrors/vuln-db)
#   RELEASE_SIGNING_KEY_FILE / RELEASE_SIGNING_KEY_ID  from CI secrets
#
# Empty/undefined variables fall back to DEFAULT_BUNDLE_DIR /
# DEFAULT_VULN_DB_MIRROR (set by the workflow env) and then to the defaults
# above, so a scheduled run without repository variables still resolves valid
# paths and fails only on genuinely missing inputs (mirror, signature, bundle).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

schedule="${REFRESH_SCHEDULE:-security}"
print_inputs=0
extra=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --schedule) schedule="$2"; shift 2 ;;
    --schedule=*) schedule="${1#*=}"; shift ;;
    --print-inputs) print_inputs=1; shift ;;
    --print-inputs=*) print_inputs="${1#*=}"; shift ;;
    --now|--trust-anchor|--repo-root)
      [ "$#" -ge 2 ] || { echo "missing value for $1" >&2; exit 2; }
      extra+=("$1" "$2"); shift 2 ;;
    --now=*|--trust-anchor=*|--repo-root=*)
      extra+=("$1"); shift ;;
    --) shift; while [ "$#" -gt 0 ]; do extra+=("$1"); shift; done ;;
    *) echo "unknown scheduled-refresh argument: $1" >&2; exit 2 ;;
  esac
done
case "$schedule" in
  security|general) ;;
  *) echo "invalid --schedule '$schedule' (want security|general)" >&2; exit 2 ;;
esac
bundle_dir="${BUNDLE_DIR:-${DEFAULT_BUNDLE_DIR:-/srv/offline-mirrors/bundle}}"
mirror="${VULN_DB_MIRROR:-${DEFAULT_VULN_DB_MIRROR:-/srv/offline-mirrors/vuln-db}}"
if [ -z "$bundle_dir" ] || [ -z "$mirror" ]; then
  echo "scheduled refresh failed: BUNDLE_DIR and VULN_DB_MIRROR must resolve to non-empty paths" >&2
  exit 1
fi
if [ "$print_inputs" = "1" ]; then
  printf 'schedule=%s\nbundle=%s\nmirror=%s\n' "$schedule" "$bundle_dir" "$mirror"
  exit 0
fi
if [ -z "${RELEASE_SIGNING_KEY_FILE:-}" ]; then
  echo "scheduled refresh failed closed: RELEASE_SIGNING_KEY_FILE is not set (CI secret store)" >&2
  exit 1
fi
if [ -z "${RELEASE_SIGNING_KEY_ID:-}" ]; then
  echo "scheduled refresh failed closed: RELEASE_SIGNING_KEY_ID is not set" >&2
  exit 1
fi
exec bash "$script_dir/refresh-bundle.sh" \
  --bundle "$bundle_dir" --mirror "$mirror" --schedule "$schedule" "${extra[@]}"
