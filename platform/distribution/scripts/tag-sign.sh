#!/usr/bin/env bash
# Create a signed annotated semver tag in the git repository, restricted in CI
# to the release pipeline/release manager by protected tag rules.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

if [ -z "${RELEASE_TAG_SIGNING_KEY_FILE:-}" ]; then
  echo "RELEASE_TAG_SIGNING_KEY_FILE must point at the tag-signing private key (CI secret store)" >&2
  exit 2
fi
if [ -z "${RELEASE_TAG_SIGNING_KEY_ID:-}" ]; then
  echo "RELEASE_TAG_SIGNING_KEY_ID must name the trusted tag-signing key" >&2
  exit 2
fi
run_distctl tag create --repo "$repo_root" --key-file "$RELEASE_TAG_SIGNING_KEY_FILE" --key-id "$RELEASE_TAG_SIGNING_KEY_ID" "$@"
