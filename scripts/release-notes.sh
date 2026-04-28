#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 <version> <output-path>"
  exit 1
}

[ $# -eq 2 ] || usage

version="$1"
output_path="$2"
changelog_path="CHANGELOG.md"

mkdir -p "$(dirname "$output_path")"

if [ ! -f "$changelog_path" ]; then
  cat >"$output_path" <<EOF
Release $version

No CHANGELOG entry was found for this release.
EOF
  exit 0
fi

section=$(
  awk -v version="$version" '
    BEGIN { in_section = 0 }
    $0 ~ "^## " version "([[:space:]]|$)" {
      in_section = 1
    }
    in_section {
      if ($0 ~ "^## " && $0 !~ "^## " version "([[:space:]]|$)") {
        exit
      }
      print
    }
  ' "$changelog_path"
)

if [ -n "${section}" ]; then
  printf '%s\n' "$section" >"$output_path"
  exit 0
fi

cat >"$output_path" <<EOF
Release $version

No CHANGELOG entry was found for this release.
EOF
