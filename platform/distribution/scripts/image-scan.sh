#!/usr/bin/env bash
# Container image scan gate. A normalised scan report (--report/SCAN_REPORT) is
# evaluated for Critical/High findings (blocking). When trivy or grype is
# installed the script scans --image/--image-file (docker image or OCI/tar
# archive), writes a normalised report and CVE findings file, and blocks on
# Critical/High findings. Without a report or scanner it fails by default
# (--require-scanner is implied); pass --allow-skip-missing-tools only for an
# explicit local skip, which is never recorded as passed.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

report="${SCAN_REPORT:-}"
image="${SCAN_IMAGE:-}"
image_file="${SCAN_IMAGE_FILE:-}"
report_out="${SCAN_REPORT_OUT:-}"
cve_out="${SCAN_CVE_FINDINGS_OUT:-}"
now="${SCAN_NOW:-}"
require_scanner=1
allow_skip=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --report) report="$2"; shift 2 ;;
    --report=*) report="${1#*=}"; shift ;;
    --image) image="$2"; shift 2 ;;
    --image=*) image="${1#*=}"; shift ;;
    --image-file) image_file="$2"; shift 2 ;;
    --image-file=*) image_file="${1#*=}"; shift ;;
    --report-out) report_out="$2"; shift 2 ;;
    --report-out=*) report_out="${1#*=}"; shift ;;
    --cve-findings-out) cve_out="$2"; shift 2 ;;
    --cve-findings-out=*) cve_out="${1#*=}"; shift ;;
    --now) now="$2"; shift 2 ;;
    --now=*) now="${1#*=}"; shift ;;
    --require-scanner) require_scanner=1; shift ;;
    --allow-skip-missing-tools) allow_skip=1; require_scanner=0; shift ;;
    *) echo "unknown image-scan flag: $1" >&2; exit 2 ;;
  esac
done

now_args=()
[ -n "$now" ] && now_args=(--now "$now")
out_args=()
[ -n "$report_out" ] && out_args+=(--report-out "$report_out")
[ -n "$cve_out" ] && out_args+=(--cve-findings-out "$cve_out")

if [ -n "$report" ]; then
  run_distctl image-scan --report "$report" "${out_args[@]}" "${now_args[@]}"
  exit 0
fi

scan_target=""
if [ -n "$image_file" ]; then
  if [ ! -f "$image_file" ]; then
    echo "image archive not found: $image_file" >&2
    exit 1
  fi
  scan_target="$image_file"
elif [ -n "$image" ]; then
  scan_target="$image"
fi

if [ -n "$scan_target" ]; then
  work="$(mktemp -d "$dist_dir/.scan.XXXXXX")"
  trap 'rm -rf "$work"' EXIT
  label="${image:-$image_file}"
  if command -v trivy >/dev/null 2>&1; then
    echo "running trivy image scan for $label (Critical/High blocking, all severities recorded)"
    if [ -n "$image_file" ]; then
      trivy image --quiet --format json --output "$work/trivy.json" --input "$image_file"
    else
      trivy image --quiet --format json --output "$work/trivy.json" "$image"
    fi
    run_distctl image-scan --trivy-json "$work/trivy.json" --image "$label" "${out_args[@]}" "${now_args[@]}"
    exit $?
  fi
  if command -v grype >/dev/null 2>&1; then
    echo "running grype image scan for $label (Critical/High blocking, all severities recorded)"
    if [ -n "$image_file" ]; then
      grype "oci-archive:$image_file" -o json --file "$work/grype.json"
    else
      grype "$image" -o json --file "$work/grype.json"
    fi
    run_distctl image-scan --grype-json "$work/grype.json" --image "$label" "${out_args[@]}" "${now_args[@]}"
    exit $?
  fi
fi

if [ "$allow_skip" -eq 1 ]; then
  echo "NOTICE: SKIPPED image scan: trivy/grype not installed and no --report supplied (not counted as passed)"
  run_distctl image-scan --image "${image:-none}" --allow-skip-missing-tools "${now_args[@]}"
  exit 0
fi
if [ "$require_scanner" -eq 1 ]; then
  echo "image scan failed: no --report supplied and neither trivy nor grype is installed on this runner" >&2
  exit 1
fi
exit 2
