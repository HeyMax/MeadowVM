#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")"
os=$(uname -s)
arch=$(uname -m)
case "$os:$arch" in
 Darwin:arm64|Darwin:x86_64|Linux:arm64|Linux:aarch64|Linux:x86_64) ;;
 *) echo "支持 Apple Silicon、Intel Mac 和 x86_64 / ARM64 Linux。" >&2; exit 1;;
esac
case "$arch" in
 arm64|aarch64) qemu=qemu-system-aarch64; packages="qemu-system-arm qemu-efi-aarch64";;
 x86_64) qemu=qemu-system-x86_64; packages="qemu-system-x86 ovmf";;
esac
if [ "$(id -u)" = 0 ]; then echo "请用普通用户执行。仅安装系统依赖需要管理员权限。" >&2; exit 1; fi
if [ "$os" = Darwin ]; then
    PATH="$PATH:/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin"
    export PATH
fi
dest=${MEADOWVM_BIN_DIR:-"$HOME/.local/bin"}
mkdir -p "$dest"
if [ -e "$dest/meadowvm" ] && [ ! -f "$dest/.meadowvm-managed" ]; then
    echo "目标路径已有其他文件。请设置 MEADOWVM_BIN_DIR 指定空目录。" >&2; exit 1
fi
if [ ! -f ./meadowvm ] && ! command -v go >/dev/null 2>&1; then
    echo "源码构建需要 Go 1.23 或更高版本。预编译包不需要 Go。" >&2; exit 1
fi
if ! command -v swtpm >/dev/null 2>&1 || ! command -v "$qemu" >/dev/null 2>&1 || ! command -v qemu-img >/dev/null 2>&1 || ! command -v ssh-keygen >/dev/null 2>&1 || ! command -v ssh >/dev/null 2>&1; then
    if [ "$os" = Darwin ] && command -v brew >/dev/null 2>&1; then
        HOMEBREW_NO_AUTO_UPDATE=1 brew install qemu swtpm
    elif [ "$os" = Linux ] && command -v apt-get >/dev/null 2>&1; then
        echo "将通过系统包管理器安装虚拟化和 SSH 依赖。"
        sudo apt-get update
        sudo apt-get install -y --no-install-recommends $packages qemu-utils openssh-client ca-certificates swtpm python3 curl tar
    else
        echo "请先安装 $qemu、qemu-img 和 OpenSSH 客户端。Mac 可使用 Homebrew 安装 qemu。" >&2; exit 1
    fi
fi
tmp=$(mktemp "$dest/.meadowvm.XXXXXX")
helpers=.
staging=
cleanup() {
    rm -f "$tmp" "$tmp.helper"
    if [ -n "$staging" ]; then rm -rf "$staging"; fi
}
trap cleanup EXIT
if [ -f ./meadowvm ]; then
    if [ -f SHA256SUMS ]; then
        if command -v sha256sum >/dev/null 2>&1; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi
    fi
    cp ./meadowvm "$tmp"
else
    CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$tmp" ./cmd/meadowvm
fi
if [ "$os" = Darwin ];then
    if [ ! -f ./meadowvm ] && [ -x desktop/macos/helpers.sh ] && command -v xcrun >/dev/null 2>&1; then
        staging=$(mktemp -d "$dest/.meadowvm-native.XXXXXXXX")
        if desktop/macos/helpers.sh "$staging" "$arch"; then
            helpers=$staging
        else
            echo '未能构建原生组件。主程序可继续安装，完整原生功能可使用 Mac 预编译包。' >&2
        fi
    fi
    for helper in meadowvm-apple meadowvm-macos;do
        if [ -x "$helpers/$helper" ]; then
            if [ -e "$dest/$helper" ] && [ ! -f "$dest/.meadowvm-managed" ];then
                echo "目标目录已有同名辅助程序，已停止安装。" >&2; exit 1
            fi
            codesign --verify --strict "$helpers/$helper"
            cp "$helpers/$helper" "$tmp.helper"
            chmod 700 "$tmp.helper"
            mv -f "$tmp.helper" "$dest/$helper"
        fi
    done
fi
chmod 700 "$tmp"
"$tmp" doctor
mv -f "$tmp" "$dest/meadowvm"
printf '%s\n' "$("$dest/meadowvm" version)" > "$dest/.meadowvm-managed"
printf '已安装到 %s/meadowvm\n' "$dest"
if [ "${MEADOWVM_INSTALL_ONLY:-0}" != 1 ]; then
    "$dest/meadowvm" up
fi
