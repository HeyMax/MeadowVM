#!/bin/sh
# Build with the macOS SDK. The supplied Go executable is copied byte-for-byte.
set -eu
if [ "$#" -ne 2 ]; then
    echo 'Usage: desktop/macos/build.sh /path/to/meadowvm /path/to/MeadowVM.app' >&2
    exit 2
fi
if [ "$(uname -s)" != Darwin ]; then echo '请在 macOS 上打包。' >&2; exit 1; fi
case "$2" in *.app) ;; *) echo '目标路径必须以 .app 结尾。' >&2; exit 2;; esac
if [ ! -f "$1" ] || [ ! -x "$1" ]; then echo '请指定可执行的 meadowvm 二进制文件。' >&2; exit 2; fi
if [ -e "$2" ] || [ -L "$2" ]; then echo '目标已存在，不会覆盖。' >&2; exit 1; fi
base=$(CDPATH= cd "$(dirname "$0")" && pwd -P)
mkdir -p "$(dirname "$2")"
parent=$(CDPATH= cd "$(dirname "$2")" && pwd -P)
target="$parent/$(basename "$2")"
work=$(mktemp -d "$parent/.meadowvm-app.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM
bundle="$work/MeadowVM.app"
out="$bundle/Contents"
mkdir -p "$out/Resources" "$out/MacOS"
mkdir -p "$out/Resources/web/vendor-licenses"
cp -R "$base/../../web/vendor-licenses/." "$out/Resources/web/vendor-licenses/"
cp "$base/../../LICENSE" "$base/../../SECURITY.md" "$out/Resources/"
cp "$base/Info.plist" "$out/Info.plist"
plutil -lint "$out/Info.plist" >/dev/null
install -m 755 "$1" "$out/Resources/meadowvm"
if [ "${MEADOWVM_NO_HELPERS:-0}" != 1 ]; then
    "$base/helpers.sh" "$out/Resources"
fi
for arch in arm64 x86_64; do
    xcrun swiftc -swift-version 5 -Osize -target "$arch-apple-macos12.0" \
        -module-cache-path "$work/modules" "$base/LaunchCore.swift" "$base/Launcher.swift" -o "$work/MeadowVM-$arch"
done
xcrun lipo -create "$work/MeadowVM-arm64" "$work/MeadowVM-x86_64" -output "$out/MacOS/MeadowVM"
xcrun swift -module-cache-path "$work/modules" "$base/Icon.swift" "$base/../../web/mark.svg" "$out/Resources/MeadowVM.icns"
codesign --force --sign - --timestamp=none "$bundle"
codesign --verify --deep --strict "$bundle"
cmp "$1" "$out/Resources/meadowvm"
# Only the creator of the destination directory can move Contents into it.
mkdir "$target"
mv "$out" "$target/Contents"
printf '已生成 %s\n' "$target"
