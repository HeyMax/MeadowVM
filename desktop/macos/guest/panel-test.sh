#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p .local
case "$#" in 0) ;; 1) test "$1" = --catalog ;; *) exit 2;; esac
work=$(mktemp -d "$PWD/.local/ui.XXXXXXXX")
echo "Test output: $work"
xcrun swiftc -swift-version 5 -target arm64-apple-macos14.0 -module-cache-path .local/cache \
    Store.swift Configuration.swift Transfer.swift Guest.swift Window.swift tests/NetworkFixture.swift tests/PanelProbe.swift -o "$work/panel-check"
codesign --force --sign - --timestamp=none --identifier org.meadowvm.macos-panel-probe \
    --entitlements Guest.entitlements "$work/panel-check"
MEADOWVM_HOME="$work/private" "$work/panel-check" "$@"
