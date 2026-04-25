#!/usr/bin/env bash
set -euo pipefail

usage() {
  code="${1:-1}"
  cat >&2 <<'EOF'
usage: scripts/ci.sh [--skip-release-smoke]

Runs the same local verification sequence used by GitHub CI:
  1. lint
  2. build
  3. test
  4. dependency cleanliness
  5. release archive smoke
EOF
  exit "$code"
}

skip_release_smoke=false
while [ "$#" -gt 0 ]; do
  case "$1" in
    --skip-release-smoke)
      skip_release_smoke=true
      shift
      ;;
    -h|--help)
      usage 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage
      ;;
  esac
done

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)

run_step() {
  echo ""
  echo "==> $*"
  "$@"
}

cd "$repo_root"

run_step make lint
run_step make build
run_step make test
run_step make deps

if [ "$skip_release_smoke" = false ]; then
  run_step make release-smoke
fi
