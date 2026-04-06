#!/bin/sh

set -eu

usage() {
	cat >&2 <<'EOF'
usage: scripts/build.sh --output <path>

Environment overrides:
  GO               Go binary to use (default: go)
  GOOS             Target OS
  GOARCH           Target architecture
  VERSION          Reserved for release workflows
  COMMIT           Reserved for release workflows
  DATE             Reserved for release workflows
EOF
	exit 1
}

output=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	--output)
		[ "$#" -ge 2 ] || usage
		output="$2"
		shift 2
		;;
	-h|--help)
		usage
		;;
	*)
		echo "unknown argument: $1" >&2
		usage
		;;
	esac
done

[ -n "$output" ] || usage

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)
go_bin=${GO:-go}

cd "$repo_root"
mkdir -p "$(dirname "$output")"
env GOOS="${GOOS:-}" GOARCH="${GOARCH:-}" \
	"$go_bin" build -o "$output" ./cmd/orxtr2

printf '%s\n' "$output"
