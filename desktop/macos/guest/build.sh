#!/bin/sh
set -eu
if [ "$#" -ne 1 ]; then echo 'Usage: desktop/macos/guest/build.sh <output>/meadowvm-macos' >&2; exit 2; fi
if [ "$(uname -s)" != Darwin ]; then echo '需要 macOS SDK。' >&2; exit 2; fi
if [ -e "$1" ] || [ -L "$1" ]; then echo '目标路径已存在，请指定新的文件。' >&2; exit 1; fi
base=$(CDPATH= cd "$(dirname "$0")" && pwd -P)
mkdir -p "$(dirname "$1")"
parent=$(CDPATH= cd "$(dirname "$1")" && pwd -P)
out="$parent/$(basename "$1")"
work=$(mktemp -d "$parent/.meadowvm-vz.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM
xcrun swiftc -swift-version 5 -target arm64-apple-macos14.0 -Osize -module-cache-path "$work/modules" \
  "$base/Store.swift" "$base/Configuration.swift" "$base/Transfer.swift" "$base/Guest.swift" \
  "$base/Window.swift" "$base/Main.swift" -o "$work/meadowvm-macos"
chmod 755 "$work/meadowvm-macos"
codesign --force --sign - --timestamp=none --identifier org.meadowvm.macos-guest \
  --entitlements "$base/Guest.entitlements" "$work/meadowvm-macos"
codesign --verify --strict "$work/meadowvm-macos"
ln "$work/meadowvm-macos" "$out"
printf 'Generated %s\n' "$out"
