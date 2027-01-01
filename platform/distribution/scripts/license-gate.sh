#!/usr/bin/env bash
# License compliance gate: permissive allowlist, AGPL boundary (no Grafana/AGPL
# in the operator image or binary), checked-in exceptions with justification +
# owner + future expiry (expired exceptions fail).
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if [ -n "${LICENSE_SBOM:-}" ] && ! has_flag --sbom "$@"; then
  extra+=(--sbom "$LICENSE_SBOM")
fi
if [ -n "${IMAGE_CONTENTS:-}" ] && ! has_flag --image-contents "$@"; then
  extra+=(--image-contents "$IMAGE_CONTENTS")
fi
if ! has_flag --allowlist "$@"; then
  extra+=(--allowlist "$repo_root/release-policy/license-allowlist.yaml")
fi
if ! has_flag --dep-licenses "$@"; then
  extra+=(--dep-licenses "$repo_root/release-policy/dependency-licenses.yaml")
fi
run_distctl license check "${extra[@]}" "$@"
