#!/usr/bin/env bash
# Collect the open P0/P1 defect ledger used by release readiness. Fails closed
# when no defect source is configured: either a tracker API (DEFECT_TRACKER_API
# + DEFECT_TRACKER_TOKEN + repository) or an offline export (--from-json).
# Tracker API collection pages through every result (DEFECTS_PAGE_SIZE,
# default 50) until an empty page, and fails closed if any page cannot be
# fetched/parsed or pagination does not terminate, so an older open P0/P1 on a
# later page can never be silently missed.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

out=""
from_json=""
api="${DEFECT_TRACKER_API:-}"
token="${DEFECT_TRACKER_TOKEN:-}"
repo="${DEFECT_TRACKER_REPO:-${GITHUB_REPOSITORY:-${CI_PROJECT_PATH:-}}}"
now="${DEFECTS_NOW:-}"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --out) out="$2"; shift 2 ;;
    --out=*) out="${1#*=}"; shift ;;
    --from-json) from_json="$2"; shift 2 ;;
    --from-json=*) from_json="${1#*=}"; shift ;;
    --api) api="$2"; shift 2 ;;
    --api=*) api="${1#*=}"; shift ;;
    --repo) repo="$2"; shift 2 ;;
    --repo=*) repo="${1#*=}"; shift ;;
    --token) token="$2"; shift 2 ;;
    --token=*) token="${1#*=}"; shift ;;
    --now) now="$2"; shift 2 ;;
    --now=*) now="${1#*=}"; shift ;;
    *) echo "unknown collect-defects flag: $1" >&2; exit 2 ;;
  esac
done
if [ -z "$out" ]; then
  echo "usage: collect-defects.sh --out FILE [--from-json EXPORT] (or DEFECT_TRACKER_API/DEFECT_TRACKER_TOKEN)" >&2
  exit 2
fi

work="$(mktemp -d "$dist_dir/.defects.XXXXXX")"
trap 'rm -rf "$work"' EXIT
raw="$from_json"
source_label="export-file"
if [ -z "$raw" ]; then
  if [ -z "$api" ] || [ -z "$token" ] || [ -z "$repo" ]; then
    echo "defects collection failed closed: set DEFECT_TRACKER_API, DEFECT_TRACKER_TOKEN and repository (GITHUB_REPOSITORY/CI_PROJECT_PATH) or provide --from-json" >&2
    exit 1
  fi
  if ! command -v curl >/dev/null 2>&1; then
    echo "defects collection failed closed: curl is required to query $api" >&2
    exit 1
  fi
  if ! command -v jq >/dev/null 2>&1; then
    echo "defects collection failed closed: jq is required to paginate and merge tracker responses" >&2
    exit 1
  fi
  page_size="${DEFECTS_PAGE_SIZE:-50}"
  if ! [[ "$page_size" =~ ^[0-9]+$ ]] || [ "$page_size" -lt 1 ]; then
    echo "defects collection failed closed: invalid DEFECTS_PAGE_SIZE '$page_size'" >&2
    exit 1
  fi
  max_pages="${DEFECTS_MAX_PAGES:-1000}"
  if ! [[ "$max_pages" =~ ^[0-9]+$ ]] || [ "$max_pages" -lt 1 ]; then
    echo "defects collection failed closed: invalid DEFECTS_MAX_PAGES '$max_pages'" >&2
    exit 1
  fi
  merged="$work/issues-merged.json"
  printf '[]\n' > "$merged"
  prev_hash=""
  page=1
  while :; do
    if [ "$page" -gt "$max_pages" ]; then
      echo "defects collection failed closed: exceeded ${max_pages} tracker pages; pagination incomplete" >&2
      exit 1
    fi
    page_file="$work/issues-page-${page}.json"
    url="${api%/}/api/v1/repos/${repo}/issues?state=all&type=issues&limit=${page_size}&page=${page}"
    echo "collecting defects page ${page} from $url"
    if ! curl -fsSL --max-time 30 -H "Authorization: token ${token}" -H "Accept: application/json" "$url" -o "$page_file"; then
      echo "defects collection failed closed: tracker request failed for page ${page}; refusing to use a truncated issue list" >&2
      exit 1
    fi
    if ! jq -e 'type == "array"' "$page_file" >/dev/null 2>&1; then
      echo "defects collection failed closed: tracker page ${page} is not a JSON array" >&2
      exit 1
    fi
    count="$(jq 'length' "$page_file")"
    if [ "$count" -eq 0 ]; then
      break
    fi
    page_hash="$(sha256_file "$page_file")"
    if [ -n "$prev_hash" ] && [ "$page_hash" = "$prev_hash" ]; then
      echo "defects collection failed closed: tracker returned an identical page ${page}; pagination cannot complete" >&2
      exit 1
    fi
    prev_hash="$page_hash"
    next="$work/issues-next.json"
    jq -s '.[0] + .[1]' "$merged" "$page_file" > "$next"
    mv "$next" "$merged"
    page=$((page + 1))
  done
  raw="$merged"
  source_label="tracker-api"
elif [ ! -f "$from_json" ]; then
  echo "defects export not found: $from_json" >&2
  exit 1
fi

now_args=()
[ -n "$now" ] && now_args=(--now "$now")
run_distctl defects collect --input "$raw" --out "$out" --source "$source_label" "${now_args[@]}"
