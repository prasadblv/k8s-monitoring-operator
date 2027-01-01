#!/usr/bin/env bash
# Scheduled offline bundle refresh (weekly security / monthly general owned by
# U15 Release): fetch validated vuln DB from the mirror, rebuild + re-sign the
# bundle, update the bundle index. Fails closed on missing/invalid/stale DB and
# leaves the existing bundle untouched.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

extra=()
if ! has_flag --repo-root "$@"; then extra+=(--repo-root "$repo_root"); fi
if ! has_flag --trust-anchor "$@"; then
  extra+=(--trust-anchor "${RELEASE_TRUST_ANCHOR:-$(default_trust_anchor)}")
fi
if ! has_flag --mirror "$@" && [ -n "${VULN_DB_MIRROR:-}" ]; then
  extra+=(--mirror "$VULN_DB_MIRROR")
fi
if ! has_flag --key-file "$@" && [ -n "${RELEASE_SIGNING_KEY_FILE:-}" ]; then
  extra+=(--key-file "$RELEASE_SIGNING_KEY_FILE")
fi
if ! has_flag --key-id "$@" && [ -n "${RELEASE_SIGNING_KEY_ID:-}" ]; then
  extra+=(--key-id "$RELEASE_SIGNING_KEY_ID")
fi
if ! has_flag --schedule "$@" && [ -n "${REFRESH_SCHEDULE:-}" ]; then
  extra+=(--schedule "$REFRESH_SCHEDULE")
fi
run_distctl bundle refresh "${extra[@]}" "$@"
