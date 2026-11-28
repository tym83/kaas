#!/bin/sh
# Build the Hugo site into site/public.
#   scripts/build-site.sh            content and data from site/
#   scripts/build-site.sh fixtures   content and data from testdata/site/
#
# The build runs on a staging copy so that fixtures and real content share
# one layout tree without touching the sources.
set -eu

root="$(cd "$(dirname "$0")/.." && pwd)"
mode="${1:-real}"
out="${OUT:-$root/site/public}"
case "$out" in /*) ;; *) out="$root/$out" ;; esac

case "$mode" in
  real) content="$root/site/content"; data="$root/site/data" ;;
  fixtures) content="$root/testdata/site/content"; data="$root/testdata/site/data" ;;
  *) echo "usage: $0 [real|fixtures]" >&2; exit 2 ;;
esac

work="$(mktemp -d "${TMPDIR:-/tmp}/kaas-site.XXXXXX")"
trap 'rm -rf "$work"' EXIT INT TERM

for entry in "$root"/site/*; do
  name="$(basename "$entry")"
  case "$name" in content|data|public|resources|*.go) continue ;; esac
  cp -R "$entry" "$work/$name"
done
mkdir -p "$work/content" "$work/data" "$work/assets"
[ -d "$content" ] && cp -R "$content/." "$work/content/"
[ -d "$data" ] && cp -R "$data/." "$work/data/"


hugo --source "$work" --destination "$out" --cleanDestinationDir --minify --logLevel warn
# go:embed needs at least one file in a clean checkout.
touch "$out/.gitkeep"
echo "site built ($mode) -> $out"
