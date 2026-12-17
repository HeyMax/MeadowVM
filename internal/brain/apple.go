package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// The helper is installed beside the management binary. Never resolve it
// through PATH, a request field, or an arbitrary current working directory.
func appleHelper() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	path := filepath.Join(filepath.Dir(exe), "meadowvm-apple")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Mode().Perm()&0111 == 0 {
		return ""
	}
	return path
}

var appleNotes = map[string]string{
	"available":           "使用此 Mac 的 Apple 智能，指令在本机处理。",
	"unsupportedOS":       "需要 macOS 26 或更高版本。",
	"deviceNotEligible":   "此 Mac 当前不符合 Apple 智能的设备或地区要求。",
	"disabled":            "Apple 智能未开启，请在系统设置中检查。",
	"notReady":            "Apple 智能模型尚未就绪，请稍后重试。",
	"missing":             "安装目录中没有可用的 meadowvm-apple 辅助程序。",
	"unavailable":         "无法连接 Apple 系统模型。",
	"tooLong":             "输入超出 Apple 模型上下文限制。",
	"unsupportedLanguage": "Apple 模型不支持当前语言或地区。",
	"invalid":             "Apple 模型没有返回有效的结构化结果。",
}

var cachedApple struct {
	sync.Mutex
	next  time.Time
	value Provider
}

func appleProvider() Provider {
	cachedApple.Lock()
	defer cachedApple.Unlock()
	if time.Now().Before(cachedApple.next) {
		return cachedApple.value
	}
	status := "unsupportedOS"
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		status, _ = runApple(ctx, nil)
	}
	cachedApple.value = Provider{ID: "apple", Name: "Apple Intelligence", Available: status == "available", Note: appleNotes[status]}
	cachedApple.next = time.Now().Add(2 * time.Minute)
	return cachedApple.value
}

func appleParse(ctx context.Context, instructions, user string, schema json.RawMessage) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New(appleNotes["unsupportedOS"])
	}
	body, err := json.Marshal(map[string]any{"instructions": instructions, "input": user, "schema": schema})
	if err != nil {
		return "", invalid
	}
	status, text := runApple(ctx, body)
	if status != "ok" {
		return "", errors.New(appleNotes[status])
	}
	return text, nil
}

func runApple(ctx context.Context, body []byte) (string, string) {
	path := appleHelper()
	if path == "" {
		return "missing", ""
	}
	var args []string
	if body == nil {
		args = []string{"--status"}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR", "__CF_USER_TEXT_ENCODING"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = bytes.NewReader(body)
	out, err := cmd.Output()
	var reply struct {
		Status string
		Result json.RawMessage
	}
	if err != nil || len(out) > maxResponse || json.Unmarshal(out, &reply) != nil {
		return "unavailable", ""
	}
	if reply.Status == "ok" && body != nil {
		return "ok", string(reply.Result)
	}
	if _, ok := appleNotes[reply.Status]; !ok || (reply.Status == "available" && body != nil) {
		return "unavailable", ""
	}
	return reply.Status, ""
}
