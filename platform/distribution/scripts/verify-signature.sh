#!/usr/bin/env bash
# Verify an image/artifact signature using ONLY the pre-pinned trust anchor
# (release-policy/trusted-signers.yaml). Keys shipped inside a bundle or
# signature envelope are never trusted.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

anchor="${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}"
args=("$@")
if ! has_flag --trust-anchor "$@"; then
  args+=(--trust-anchor "$anchor")
fi
if ! has_flag --signature "$@"; then
  echo "verify-signature.sh requires --signature <file>" >&2
  exit 2
fi
run_distctl verify signature "${args[@]}"
