#!/usr/bin/env bash
# Installs apt packages on a CI runner without failing on the Microsoft apt
# repository that GitHub's ubuntu-26.04 runner image preconfigures. That repo
# returns 403 on `apt-get update`, which would fail every job even though the
# packages themselves come from Ubuntu's archive.
#
# Only apt source files that reference packages.microsoft.com are disabled
# (renamed to *.disabled, which apt ignores). Every other source is left alone,
# and a failing `apt-get update` or `apt-get install` fails the step.
#
# Usage: apt-install.sh <package>...
#
# Overridable for tests (defaults match the runner):
#   APT_ROOT   apt configuration directory   (default /etc/apt)
#   APT_GET    apt-get binary                (default apt-get)
#   APT_SUDO   privilege wrapper; set empty to run without one (default sudo)
set -euo pipefail

if (($# == 0)); then
  echo "usage: apt-install.sh <package>..." >&2
  exit 2
fi

APT_ROOT="${APT_ROOT:-/etc/apt}"
APT_GET="${APT_GET:-apt-get}"
APT_SUDO="${APT_SUDO-sudo}"
MICROSOFT_REPO_PATTERN='packages\.microsoft\.com'

# run_root runs a command through the privilege wrapper when one is configured.
run_root() {
  if [[ -n "$APT_SUDO" ]]; then
    "$APT_SUDO" "$@"
  else
    "$@"
  fi
}

# disable_microsoft_sources renames every sources.list.d entry that references
# the Microsoft repo. The main sources.list is reported but not moved, because it
# normally holds the Ubuntu archive itself.
disable_microsoft_sources() {
  local source_file
  local -a matches=()

  shopt -s nullglob
  for source_file in "$APT_ROOT"/sources.list.d/*.list "$APT_ROOT"/sources.list.d/*.sources; do
    if grep -q "$MICROSOFT_REPO_PATTERN" "$source_file"; then
      matches+=("$source_file")
    fi
  done
  shopt -u nullglob

  if [[ -f "$APT_ROOT/sources.list" ]] && grep -q "$MICROSOFT_REPO_PATTERN" "$APT_ROOT/sources.list"; then
    echo "::warning::$APT_ROOT/sources.list references packages.microsoft.com; left in place" >&2
  fi

  for source_file in "${matches[@]+"${matches[@]}"}"; do
    echo "Disabling apt source that references packages.microsoft.com: $source_file"
    run_root mv -- "$source_file" "$source_file.disabled"
  done
}

disable_microsoft_sources
run_root "$APT_GET" update
run_root "$APT_GET" install -y "$@"
