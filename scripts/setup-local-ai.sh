#!/bin/sh
# Optional. Keep the base installation independent of any model or inference server.
set -eu
umask 077
command -v llama-completion >/dev/null || { echo '请先安装 llama.cpp，macOS 可以使用 brew install llama.cpp。' >&2; exit 1; }
name=qwen2.5-0.5b-instruct-q4_k_m.gguf
dest="$HOME/.local/share/meadowvm/models"
url="https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/$name"
sha=74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db
mkdir -p "$dest"
cd "$dest"
[ ! -e "$name" ] || { echo "该文件已存在，保留不变 $dest/$name"; exit 1; }
tmp=$(mktemp .download-XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
curl -fL --proto '=https' --proto-redir '=https' --retry 2 --max-time 1200 --max-filesize 491400032 "$url" -o "$tmp"
if command -v sha256sum >/dev/null; then printf '%s  %s\n' "$sha" "$tmp" | sha256sum -c -
else printf '%s  %s\n' "$sha" "$tmp" | shasum -a 256 -c -
fi
chmod 400 "$tmp"
ln "$tmp" "$name"
echo '已准备本地模型。重新打开 Meadow 对话后即可选择。'
