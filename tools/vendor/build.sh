#!/bin/sh
# Rebuild web/vendor/galaxy3d.bundle.js. Requires node + npm.
# Usage: tools/vendor/build.sh   (run from anywhere)
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$here/package.json" "$here/package-lock.json" "$here/entry.js" "$work/"
cd "$work"
npm ci --no-audit --no-fund
./node_modules/.bin/esbuild entry.js --bundle --minify --format=iife --target=es2020 \
  --legal-comments=eof --outfile="$here/../../web/vendor/galaxy3d.bundle.js"
echo "wrote web/vendor/galaxy3d.bundle.js"
