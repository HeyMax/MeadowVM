#!/bin/sh
set -eu
cd "$(dirname "$0")"
archive=../novnc-1.7.0-source.tgz
dest=$(pwd)/../../viewer.js
want='ucEJOx4T2avIRCleodk7YobZj5O2Ga2AeLfQ69A/yjG9HHba2+PDgwSkN3FttrmG+70ZGx21sElNFouK13RzyA=='
got=$(openssl dgst -sha512 -binary "$archive" | openssl base64 -A)
[ "$want" = "$got" ] || { echo "noVNC source integrity check failed" >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/novnc"
tar -xzf "$archive" -C "$tmp/novnc" --strip-components=1
cp package.json package-lock.json viewer-entry.js prepare.cjs "$tmp/"
cd "$tmp"
npm ci --ignore-scripts --no-audit --no-fund
node prepare.cjs
./node_modules/.bin/esbuild viewer-entry.js --bundle --format=iife --target=es2020 \
  --minify --legal-comments=inline --charset=utf8 \
  --banner:js='/*! MeadowVM viewer (MIT) | noVNC 1.7.0 © noVNC authors (MPL-2.0, modified) | full source, patches, pako and other notices: web/vendor-licenses/ */' \
  --outfile=viewer.js
case "${1:-}" in
  --check) cmp viewer.js "$dest"; echo "PASS: rebuilt viewer.js matches byte-for-byte" ;;
  "") cp viewer.js "$dest" ;;
  *) echo "usage: build.sh [--check]" >&2; exit 2 ;;
esac
