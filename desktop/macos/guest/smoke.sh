#!/bin/sh
# No GUI and no network. The temporary files contain no VM data.
set -eu
cd "$(dirname "$0")"
mkdir -p .local
work="$(mktemp -d "$PWD/.local/smoke.XXXXXXXX")"
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM
./build.sh "$work/meadowvm-macos"
if ./build.sh "$work/meadowvm-macos" >/dev/null 2>&1; then echo 'Unexpected overwrite' >&2; exit 1; fi
codesign --verify --strict "$work/meadowvm-macos"
codesign -d --entitlements - --xml "$work/meadowvm-macos" > "$work/signed.plist"
plutil -lint "$work/signed.plist"
xcrun swiftc -swift-version 5 -target arm64-apple-macos14.0 -module-cache-path "$work/cache" Store.swift Configuration.swift tests/NetworkFixture.swift tests/StatusProbe.swift -o "$work/check"
"$work/check" "$work"
xcrun swiftc -swift-version 5 -target arm64-apple-macos14.0 -module-cache-path "$work/cache" Store.swift Configuration.swift Transfer.swift tests/TransferProbe.swift -o "$work/transfer"
"$work/transfer" "$work"
for action in --install-latest --install-file; do
    result=0
    MEADOWVM_HOME="$work/denied" "$work/meadowvm-macos" "$action" 2>/dev/null || result=$?
    test "$result" = 2
    test ! -e "$work/denied"
done
echo 'PASS: missing Apple license argument rejected before accessing the guest home'
