#!/usr/bin/env bash
set -euo pipefail

usage() {
  code="${1:-1}"
  cat >&2 <<'EOF'
usage: scripts/check-release-ready.sh [--require-new-tag] [version]

version defaults to v$(cat VERSION). Stable releases require a matching
CHANGELOG.md section. Pre-release tags may use a suffix such as -rc.1.
EOF
  exit "$code"
}

case "${1:-}" in
  -h|--help)
    usage 0
    ;;
esac

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)
require_new_tag=false
version=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --require-new-tag)
      require_new_tag=true
      shift
      ;;
    -h|--help)
      usage 0
      ;;
    *)
      if [ -n "$version" ]; then
        echo "unexpected extra argument: $1" >&2
        usage
      fi
      version="$1"
      shift
      ;;
  esac
done

if [ -z "$version" ]; then
  if [ ! -f "$repo_root/VERSION" ]; then
    echo "VERSION file is missing" >&2
    exit 1
  fi
  version="v$(tr -d '[:space:]' <"$repo_root/VERSION")"
fi

if ! echo "$version" | grep -qE '^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.]+)?$'; then
  echo "version must match vX.Y.Z or vX.Y.Z-suffix: $version" >&2
  exit 1
fi

if [ ! -f "$repo_root/VERSION" ]; then
  echo "VERSION file is missing" >&2
  exit 1
fi

repo_version=$(tr -d '[:space:]' <"$repo_root/VERSION")
tag_without_v=${version#v}
tag_base=${tag_without_v%%-*}
if [ "$repo_version" != "$tag_base" ]; then
  echo "VERSION file ($repo_version) does not match release tag base ($tag_base)" >&2
  exit 1
fi

if [ "$require_new_tag" = true ] && git -C "$repo_root" rev-parse "$version" >/dev/null 2>&1; then
  echo "tag already exists: $version" >&2
  exit 1
fi

if ! echo "$version" | grep -qE -- '-(rc|alpha|beta|dev)'; then
  if [ ! -f "$repo_root/CHANGELOG.md" ]; then
    echo "CHANGELOG.md is required for stable releases" >&2
    exit 1
  fi
  if ! grep -qE "^## ${version}([[:space:]]|$)" "$repo_root/CHANGELOG.md"; then
    echo "CHANGELOG.md is missing a section for $version" >&2
    exit 1
  fi
fi

tmp_notes=$(mktemp "${TMPDIR:-/tmp}/orxtr2-release-notes.XXXXXX")
trap 'rm -f "$tmp_notes"' EXIT INT TERM HUP
"$repo_root/scripts/release-notes.sh" "$version" "$tmp_notes"
if [ ! -s "$tmp_notes" ]; then
  echo "release notes generation produced an empty file" >&2
  exit 1
fi

echo "release-ready: $version"
