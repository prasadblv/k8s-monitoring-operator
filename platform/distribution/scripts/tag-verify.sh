#!/usr/bin/env bash
# Enforce a signed annotated semver release tag (vMAJOR.MINOR.PATCH) signed by
# the trusted tag-signing key. Rejects unsigned/lightweight tags, non-semver
# tags, unknown/revoked/artifact keys and mismatched tag/commit bindings.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

anchor="${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}"
args=("$@")
if ! has_flag --trust-anchor "$@"; then
  args+=(--trust-anchor "$anchor")
fi
if ! has_flag --repo "$@" && ! has_flag --tag-object-file "$@"; then
  args+=(--repo "$repo_root")
fi
if ! has_flag --tag "$@"; then
  echo "tag-verify.sh requires --tag vMAJOR.MINOR.PATCH" >&2
  exit 2
fi
run_distctl tag verify "${args[@]}"
