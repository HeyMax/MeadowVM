// Package tinyllm runs a verified, optional small GGUF in a short-lived CPU
// process. User input is piped over stdin. No daemon, logs or prompt cache.
package tinyllm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const Name = "qwen2.5-0.5b-instruct-q4_k_m.gguf"
const SHA = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
const Size = 491400032

func Path() string {
	if p := os.Getenv("MEADOWVM_GGUF"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "meadowvm", "models", Name)
}
func Available() bool {
	_, e := exec.LookPath("llama-completion")
	if e != nil {
		return false
	}
	info, e := os.Lstat(Path())
	return e == nil && info.Mode().IsRegular() && info.Size() == Size && info.Mode().Perm()&0022 == 0
}
func Parse(ctx context.Context, instructions, text string, schema json.RawMessage) (json.RawMessage, error) {
	if !Available() {
		return nil, errors.New("请先安装 llama.cpp 和指定的 Qwen 小模型")
	}
	if strings.Contains(text, "<|") || strings.ContainsRune(text, 0) {
		return nil, errors.New("请使用普通文字描述需求")
	}
	path := Path()
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("本地模型读取失败")
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil || fmt.Sprintf("%x", h.Sum(nil)) != SHA {
		return nil, errors.New("本地模型校验失败，请重新下载")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	parts := "<|im_start|>system\n" + instructions + "<|im_end|>\n<|im_start|>user\n" + text + "<|im_end|>\n<|im_start|>assistant\n"
	cmd := exec.CommandContext(ctx, "llama-completion", "--offline", "-m", path, "-f", "/dev/stdin", "--device", "none", "-ngl", "0", "--no-op-offload", "-fit", "off", "-c", "3072", "-n", "192", "-t", "4", "--temp", "0", "--no-conversation", "--no-display-prompt", "--no-warmup", "--no-escape", "--simple-io", "--json-schema", string(schema))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=/nonexistent"}
	cmd.Stdin = strings.NewReader(parts)
	buf, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errors.New("本地模型运行失败，请核对 llama.cpp 版本")
	}
	buf = bytes.TrimSpace(bytes.TrimSuffix(bytes.TrimSpace(buf), []byte("[end of text]")))
	if !json.Valid(buf) {
		return nil, errors.New("本地模型未给出完整指令，未执行任何操作。可换句话说或选择离线指令。")
	}
	return json.RawMessage(buf), nil
}
