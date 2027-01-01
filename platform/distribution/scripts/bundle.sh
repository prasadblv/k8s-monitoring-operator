#!/usr/bin/env bash
# Offline OCI bundle assembler / validator.
#   bundle.sh [build flags]        assemble bundle/ with checksums + signature
#   bundle.sh verify --dir <dir>   validate bundle (alias: validate)
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

sub="${1:-build}"
case "$sub" in
  verify|validate)
    shift
    args=("$@")
    if ! has_flag --trust-anchor "$@"; then
      args+=(--trust-anchor "${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}")
    fi
    run_distctl bundle validate "${args[@]}"
    exit 0
    ;;
  build) shift ;;
esac

anchor="${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}"
extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --images-file "$@"; then extra+=(--images-file "$repo_root/config/build/bundle-images.yaml"); fi
if ! has_flag --chart-dir "$@"; then extra+=(--chart-dir "$repo_root/config/helm/operator-core"); fi
if ! has_flag --crd-dir "$@"; then extra+=(--crd-dir "$repo_root/config/crd/bases"); fi
if ! has_flag --rbac-file "$@"; then extra+=(--rbac-file "$repo_root/config/rbac/role.yaml"); fi
if ! has_flag --webhook-file "$@"; then extra+=(--webhook-file "$repo_root/config/webhook/webhook.yaml"); fi
if ! has_flag --manager-dir "$@"; then extra+=(--manager-dir "$repo_root/config/manager"); fi
if ! has_flag --olm-dir "$@"; then extra+=(--olm-dir "$repo_root/config/olm"); fi
if ! has_flag --docs-dir "$@"; then extra+=(--docs-dir "$repo_root/docs"); fi
if ! has_flag --security-file "$@"; then extra+=(--security-file "$repo_root/SECURITY.md"); fi
if ! has_flag --trust-anchor "$@"; then extra+=(--trust-anchor "$anchor"); fi
if ! has_flag --upgrade-fixture-dir "$@" && [ -d "$repo_root/platform/operator/test/e2e/fixtures/upgrade" ] && [ "${BUNDLE_INCLUDE_UPGRADE_FIXTURE:-1}" = "1" ]; then
  extra+=(--upgrade-fixture-dir "$repo_root/platform/operator/test/e2e/fixtures/upgrade")
fi
if ! has_flag --signing-key-file "$@" && [ -n "${RELEASE_SIGNING_KEY_FILE:-}" ]; then
  extra+=(--signing-key-file "$RELEASE_SIGNING_KEY_FILE")
fi
if ! has_flag --key-id "$@" && [ -n "${RELEASE_SIGNING_KEY_ID:-}" ]; then
  extra+=(--key-id "$RELEASE_SIGNING_KEY_ID")
fi
run_distctl bundle build "${extra[@]}" "$@"
