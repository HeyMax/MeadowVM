#!/bin/sh
# Build local bundles; no credentials, data directories or OS images are packaged.
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist
work=$(mktemp -d "${TMPDIR:-/tmp}/meadowvm-bundle.XXXXXX")
trap 'rm -rf "$work"' EXIT
for pair in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do
  folder="meadowvm-$pair"
  out="$work/$folder"
  mkdir -p "$out"
  CGO_ENABLED=0 GOOS="${pair%-*}" GOARCH="${pair#*-}" go build -buildvcs=false -trimpath -ldflags='-s -w' -o "$out/meadowvm" ./cmd/meadowvm
  cp install.sh README.md ROADMAP.md CONTRIBUTING.md LICENSE SECURITY.md "$out/"
  cp scripts/setup-local-ai.sh "$out/"
  mkdir -p "$out/scripts" "$out/internal/images"
  cp scripts/check-catalog.py scripts/windows-netkvm.py scripts/windows-game-fixture.py scripts/agent-roundtrip.py "$out/scripts/"
  cp internal/images/catalog.json "$out/internal/images/"
  mkdir -p "$out/docs/screenshots" "$out/desktop/windows"
  cp docs/*.md "$out/docs/"
  cp docs/screenshots/*.png "$out/docs/screenshots/"
  cp desktop/windows/README.md "$out/desktop/windows/"
  mkdir -p "$out/desktop/macos/guest"
  cp desktop/macos/guest/README.md "$out/desktop/macos/guest/"
  mkdir -p "$out/web/tests"
  cp web/tests/README.md web/tests/viewer.md "$out/web/tests/"
  cp -R web/vendor-licenses "$out/web/"
  case "$pair" in darwin-*) cp '打开MeadowVM.command' "$out/";; esac
  if [ "$(uname -s)" = Darwin ] && [ "${pair%-*}" = darwin ]; then
    desktop/macos/helpers.sh "$out" "${pair#*-}"
  fi
  (cd "$out"; shasum -a 256 meadowvm > SHA256SUMS
   for helper in meadowvm-apple meadowvm-macos; do if [ -f "$helper" ]; then shasum -a 256 "$helper" >> SHA256SUMS; fi; done)
  COPYFILE_DISABLE=1 tar -czf "dist/$folder.tar.gz" -C "$work" "$folder"
done
for arch in amd64 arm64; do
  out="$work/MeadowVM-Connect-windows-$arch"
  mkdir -p "$out/web"
  CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -buildvcs=false -trimpath -ldflags='-s -w' -o "$out/MeadowVM-Connect.exe" ./cmd/meadow-connect
  cp LICENSE SECURITY.md docs/connect.md "$out/"
  cp -R web/vendor-licenses "$out/web/"
  (cd "$out"; shasum -a 256 MeadowVM-Connect.exe > SHA256SUMS)
  (cd "$work"; zip -q -r "MeadowVM-Connect-windows-$arch.zip" "MeadowVM-Connect-windows-$arch")
  mv "$work/MeadowVM-Connect-windows-$arch.zip" dist/
  wsl="MeadowVM-WSL2-windows-$arch"
  cp -R "$work/meadowvm-linux-$arch" "$work/$wsl"
  cp desktop/windows/Start-MeadowVM.cmd desktop/windows/Start-MeadowVM.ps1 "$work/$wsl/"
  cp desktop/windows/README.md "$work/$wsl/README-Windows.md"
  (cd "$work/$wsl"; shasum -a 256 meadowvm install.sh > SHA256SUMS)
  (cd "$work"; zip -q -r "$wsl.zip" "$wsl")
  mv "$work/$wsl.zip" dist/
done
if [ "$(uname -s)" = Darwin ]; then
    xcrun lipo -create "$work/meadowvm-darwin-arm64/meadowvm" "$work/meadowvm-darwin-amd64/meadowvm" -output "$work/meadowvm"
    codesign --force --sign - --timestamp=none "$work/meadowvm"
    desktop/macos/build.sh "$work/meadowvm" "$work/MeadowVM.app"
    ditto -ck --keepParent --norsrc "$work/MeadowVM.app" "$work/MeadowVM-mac-universal.zip"
    mv "$work/MeadowVM-mac-universal.zip" dist/
fi
(cd dist; shasum -a 256 *.tar.gz *.zip > SHA256SUMS)
