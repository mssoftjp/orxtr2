#!/bin/sh

set -eu

go_bin=${GO:-go}
tmpdir="$(mktemp -d)"
restore_needed=1
cleanup() {
  if [ "$restore_needed" -eq 1 ]; then
    cp "$tmpdir/go.mod" go.mod
    if [ -f "$tmpdir/go.sum" ]; then
      cp "$tmpdir/go.sum" go.sum
    else
      rm -f go.sum
    fi
  fi
  rm -rf "$tmpdir"
}
trap cleanup EXIT INT TERM

cp go.mod "$tmpdir/go.mod"
if [ -f go.sum ]; then
  cp go.sum "$tmpdir/go.sum"
fi

"$go_bin" mod tidy

changed=0
if ! cmp -s go.mod "$tmpdir/go.mod"; then
  changed=1
fi

if [ -f go.sum ] && [ ! -f "$tmpdir/go.sum" ]; then
  changed=1
elif [ ! -f go.sum ] && [ -f "$tmpdir/go.sum" ]; then
  changed=1
elif [ -f go.sum ] && [ -f "$tmpdir/go.sum" ] && ! cmp -s go.sum "$tmpdir/go.sum"; then
  changed=1
fi

if [ "$changed" -ne 0 ]; then
  echo "go.mod/go.sum would change after 'go mod tidy' - run it and commit the result" >&2
  exit 1
fi

restore_needed=0
