#!/bin/sh
# Copies the license and notice files of Go, and of every module a Go binary
# embeds, to a directory: their terms ask for them next to the binary.
#
#   collect-licenses.sh BINARY DIRECTORY
#
# Run it where go.mod is. It fails on a module without a license file.

set -eu

binary="$1"
out="$2"

info="$(go version -m "$binary")"
modules="$(printf '%s\n' "$info" | awk '$1 == "dep" { print $2 }')"
if [ -z "$modules" ]; then
  echo "collect licenses: no module in $binary" >&2
  exit 1
fi

mkdir -p "$out/go"
cp "$(go env GOROOT)/LICENSE" "$out/go/"

# shellcheck disable=SC2086
dirs="$(go list -m -f '{{.Path}}@{{.Version}} {{.Dir}}' $modules)"

printf '%s\n' "$dirs" | while read -r module dir; do
  root=.
  case "$module" in
    # Gotenberg ships litho under its own license, as the copyright owner of
    # both allows. The data and code litho embeds keep theirs.
    github.com/gotenberg/litho@*) root=pkg ;;
  esac

  mkdir -p "$out/$module"
  (
    cd "$dir"
    find "$root" -type f \
      \( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'COPYING*' -o -iname 'NOTICE*' -o -iname 'PATENTS*' \) \
      -not -name '*.go' -not -path '*/testdata/*' \
      -exec sh -ec '
        dir="$1"; shift
        for file; do
          mkdir -p "$dir/$(dirname "$file")"
          install -m 644 "$file" "$dir/$file"
        done
      ' sh "$out/$module" {} +
  )

  if [ -z "$(find "$out/$module" -type f)" ]; then
    echo "collect licenses: no license file in $module" >&2
    exit 1
  fi
done
