#!/bin/sh
# Headless only. The fake CLI cannot launch a browser, QEMU, or a real MeadowVM service.
set -eu
cd "$(dirname "$0")"
mkdir -p .local
scratch=$(mktemp -d "$PWD/.local/check.XXXXXXXX")
trap 'rm -rf "$scratch"' EXIT
trap 'exit 1' INT TERM
app="$scratch/MeadowVM Test.app"
cat > "$scratch/fake" <<'FAKE'
#!/bin/sh
set -eu
test "$PATH" = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
test "$MEADOWVM_NO_BROWSER" = 1
case "$1" in
doctor)
    case "$MOCK_CASE" in
        qemu) echo '{"problem":"缺少 qemu-img"}'; exit 1;;
        ssh) echo '{"problem":"缺少 ssh-keygen"}'; exit 1;;
    esac
    echo '{"problem":""}'
    ;;
up)
    [ "$MOCK_CASE" != fail ] || exit 1
    host=127.0.0.1
    if [ "$MOCK_CASE" = unsafe ]; then host=example.invalid; fi
    port=$MEADOWVM_PORT
    if [ "$port" = 0 ]; then port=56789; fi
    printf 'http://%s:%s/#token=%064x\n' "$host" "$port" 1
    echo 'MEADOWVM_STDERR_CANARY' >&2
    ;;
*) exit 1;;
esac
FAKE
chmod 755 "$scratch/fake"
./build.sh "$scratch/fake" "$app"
if ./build.sh "$scratch/fake" "$app" 2>/dev/null; then echo 'Unexpected overwrite' >&2; exit 1; fi
codesign --verify --deep --strict "$app"
xcrun lipo "$app/Contents/MacOS/MeadowVM" -verify_arch arm64 x86_64
cmp "$scratch/fake" "$app/Contents/Resources/meadowvm"
xcrun swiftc -swift-version 5 -module-cache-path "$scratch/cache" LaunchCore.swift tests/Probe.swift -o "$scratch/probe"
result=$("$scratch/probe" "$app/Contents/Resources" 2>&1) || { echo 'MeadowVM launch probe failed' >&2; exit 1; }
case "$result" in *'#token='*|*MEADOWVM_STDERR_CANARY*) echo 'Unexpected output' >&2; exit 1;; esac
printf '%s\n' "$result"
