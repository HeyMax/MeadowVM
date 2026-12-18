// Package agents describes explicit, local stdio connections. Client names are
// display labels, never security principals.
package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Client struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Format         string     `json:"format"`
	InstallCommand string     `json:"installCommand,omitempty"`
	Snippet        string     `json:"snippet"`
	Steps          []string   `json:"steps"`
	Available      bool       `json:"available"`
	ConnectedAt    *time.Time `json:"connectedAt,omitempty"`
	CalledAt       *time.Time `json:"calledAt,omitempty"`
	LastTool       string     `json:"lastTool,omitempty"`
}

func Valid(id string) bool {
	switch id {
	case "codex", "deepseek", "antigravity", "claude":
		return true
	}
	return false
}

func installed(name string, paths ...string) bool {
	if _, err := exec.LookPath(name); err == nil {
		return true
	}
	home, _ := os.UserHomeDir()
	for _, p := range append(paths, filepath.Join(home, ".local", "bin", name)) {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
			return true
		}
	}
	return false
}

func Clients() []Client {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		exe = "meadowvm"
	}
	return Profiles(exe)
}
func Profiles(exe string) []Client {
	shell := "'" + strings.ReplaceAll(exe, "'", "'\\''") + "'"
	quoted, _ := json.Marshal(exe)
	agy, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"meadowvm": map[string]any{"command": exe, "args": []string{"mcp", "--client", "antigravity"}}}}, "", "  ")
	return []Client{
		{ID: "codex", Name: "GPT · Codex", Format: "shell", Available: installed("codex", "/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex", "/Applications/Codex.app/Contents/Resources/codex"),
			Snippet: "codex mcp add meadowvm -- " + shell + " mcp --client codex",
			Steps:   []string{"在已登录的 Codex 终端运行这条命令，已有同名连接时先核对配置。", "新开一个 Codex 会话，要求它调用 MeadowVM 查看环境。此入口使用 Codex，普通 ChatGPT 对话不会自动连接。"}},
		{ID: "deepseek", InstallCommand: shell + " agents install deepseek", Name: "DeepSeek Harness", Format: "yaml", Available: installed("dsh", "/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh"),
			Snippet: fmt.Sprintf("- insert:\n    - id: mcp-meadowvm\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        serverName: meadowvm\n        transport: stdio\n        command: %s\n        args: [\"mcp\", \"--client\", \"deepseek\"]", quoted),
			Steps:   []string{"退出 Harness，在 ~/.dsh/profiles/desktop/cordis.patch.yml 的顶层列表末尾追加这一项。请保留其他配置，不要重复添加。", "重新打开 Harness。命令行也可以保存为 meadowvm.yml，用 dsh headless --patch ./meadowvm.yml 加载。"}},
		{ID: "antigravity", InstallCommand: shell + " agents install antigravity", Name: "Antigravity", Format: "json", Available: installed("agy", "/Applications/Antigravity.app/Contents/MacOS/Antigravity"),
			Snippet: string(agy), Steps: []string{"在 Antigravity 的 MCP 设置中打开配置。默认文件是 ~/.gemini/config/mcp_config.json。", "将 meadowvm 合并到 mcpServers，保留其他服务器。保存并重新加载 MCP。"}},
		{ID: "claude", Name: "Claude Code", Format: "shell", Available: installed("claude"),
			Snippet: "claude mcp add --transport stdio --scope user meadowvm -- " + shell + " mcp --client claude",
			Steps:   []string{"在装有 Claude Code 的终端运行这条命令。已有同名配置时先核对。", "新开会话，用 /mcp 查看连接。此接入方案尚未用 Claude 账号实测。"}},
	}
}
