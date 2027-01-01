#!/usr/bin/env bash
# Produce cosign-compatible image signatures + SLSA-style provenance and
# artifact/checksum signatures. Signing keys are supplied via CI secret files,
# never from the repository.
set -euo pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

sub="${1:-}"
case "$sub" in
  artifact|image) shift ;;
  *)
    echo "usage: sign.sh artifact|image [flags] (see docs/release-runbook.md)" >&2
    exit 2
    ;;
esac

extra=()
if ! has_flag --key-file "$@" && [ -n "${RELEASE_SIGNING_KEY_FILE:-}" ]; then
  extra+=(--key-file "$RELEASE_SIGNING_KEY_FILE")
fi
if ! has_flag --key-id "$@" && [ -n "${RELEASE_SIGNING_KEY_ID:-}" ]; then
  extra+=(--key-id "$RELEASE_SIGNING_KEY_ID")
fi
run_distctl sign "$sub" "${extra[@]}" "$@"
