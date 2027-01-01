#!/usr/bin/env bash
# Optional external-tool integration dry-run. Runs the fixture packaging flow
# (verify-packaging.sh, which needs no external tools) and records explicit
# SKIPPED notices for optional external tools that are absent (docker/buildx,
# trivy/grype, cosign, operator-sdk scorecard cluster run). Skipped tools are
# never reported as passed.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

echo "== packaging fixture flow =="
bash "$script_dir/verify-packaging.sh"

echo "== optional external tool availability =="
if command -v docker >/dev/null 2>&1; then
  echo "docker present: real multi-arch build command: bash scripts/build-multiarch.sh --version <v> --commit <sha> --out-dir <dir>"
else
  echo "NOTICE: SKIPPED real docker buildx multi-arch build: docker not installed (dry-run fixtures used above)"
fi
for tool in cosign syft trivy grype yamllint actionlint; do
  if command -v "$tool" >/dev/null 2>&1; then
    echo "$tool present (release pipeline runs the full step)"
  else
    echo "NOTICE: SKIPPED $tool integration: $tool not installed (fixture-based checks used instead; not counted as passed)"
  fi
done
if command -v operator-sdk >/dev/null 2>&1; then
  if [ "${RUN_OLM_SCORECARD:-0}" = "1" ]; then
    echo "== operator-sdk scorecard =="
    bash "$script_dir/olm-validate.sh" --scorecard --scorecard-bin operator-sdk --require-scorecard
  else
    echo "NOTICE: SKIPPED operator-sdk scorecard execution: requires a cluster context; set RUN_OLM_SCORECARD=1 in a cluster-capable runner (structural OLM validation already ran)"
  fi
else
  echo "NOTICE: SKIPPED operator-sdk scorecard: operator-sdk not installed"
fi
echo "package-build-dryrun finished (see NOTICE lines above for skipped optional tools)"
