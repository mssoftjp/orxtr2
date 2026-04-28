#!/bin/sh

set -eu

usage() {
	cat >&2 <<'EOF'
usage: scripts/build.sh --output <path>

Environment overrides:
  GO               Go binary to use (default: go)
  GOOS             Target OS
  GOARCH           Target architecture
  VERSION          Build version (default: VERSION file or dev)
  COMMIT           Build commit (default: current git commit or unknown)
  DATE             Build date (default: current UTC time)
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
version=${VERSION:-}
commit=${COMMIT:-}
date=${DATE:-}

if [ -z "$version" ] && [ -f "$repo_root/VERSION" ]; then
	version=$(tr -d '[:space:]' <"$repo_root/VERSION")
fi
if [ -z "$version" ]; then
	version=dev
fi
if [ -z "$commit" ]; then
	commit=$(git -C "$repo_root" rev-parse --short HEAD 2>/dev/null || true)
fi
if [ -z "$commit" ]; then
	commit=unknown
fi
if [ -z "$date" ]; then
	date=$(date -u +%Y-%m-%dT%H:%M:%SZ)
fi

ldflags="-X github.com/mssoftjp/orxtr2/internal/version.Version=$version -X github.com/mssoftjp/orxtr2/internal/version.Commit=$commit -X github.com/mssoftjp/orxtr2/internal/version.Date=$date"

cd "$repo_root"
mkdir -p "$(dirname "$output")"
env GOOS="${GOOS:-}" GOARCH="${GOARCH:-}" \
	"$go_bin" build -ldflags "$ldflags" -o "$output" ./cmd/orxtr2

printf '%s\n' "$output"
