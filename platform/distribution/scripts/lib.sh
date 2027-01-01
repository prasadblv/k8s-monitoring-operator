#!/usr/bin/env bash
# Shared helpers for distribution packaging scripts.

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist_dir="$(cd "$script_dir/.." && pwd)"
repo_root="$(cd "$dist_dir/../.." && pwd)"

run_distctl() {
  if [ -n "${DISTCTL_BIN:-}" ] && [ -x "${DISTCTL_BIN}" ]; then
    "${DISTCTL_BIN}" "$@"
  elif [ -x "$dist_dir/bin/distctl" ]; then
    "$dist_dir/bin/distctl" "$@"
  else
    (cd "$dist_dir" && go run ./cmd/distctl "$@")
  fi
}

has_flag() {
  local needle="$1"
  shift
  local a
  for a in "$@"; do
    if [ "$a" = "$needle" ] || [ "${a%%=*}" = "$needle" ]; then
      return 0
    fi
  done
  return 1
}

default_trust_anchor() {
  printf '%s\n' "$repo_root/release-policy/trusted-signers.yaml"
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

sha256_stdin() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum | awk '{print $1}'
  else
    shasum -a 256 | awk '{print $1}'
  fi
}
