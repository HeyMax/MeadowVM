#!/bin/sh
# Optional native modules are independent executables, never loaded by the daemon.
set -eu
base=$(CDPATH= cd "$(dirname "$0")" && pwd -P)
out=$1
apple="$out/meadowvm-apple"
work=$(mktemp -d "${TMPDIR:-/tmp}/meadow-helpers.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
if [ -d "$(xcrun --show-sdk-path)/System/Library/Frameworks/FoundationModels.framework" ]; then
    for arch in arm64 x86_64; do
        xcrun swiftc -swift-version 5 -Osize -target "$arch-apple-macos14.0" -module-cache-path "$work/modules" -Xlinker -weak_framework -Xlinker FoundationModels "$base/../../internal/brain/apple/main.swift" -o "$work/$arch"
    done
    xcrun lipo -create "$work/arm64" "$work/x86_64" -output "$apple"
    chmod 755 "$apple"
    codesign --force --sign - --timestamp=none "$apple"
    codesign --verify --strict "$apple"
fi
if [ "${2:-universal}" != amd64 ] && [ "${2:-universal}" != x86_64 ];then
    "$base/guest/build.sh" "$out/meadowvm-macos"
fi
