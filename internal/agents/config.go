package agents

// These helpers run only on an explicit local CLI command. They are never
// registered as a browser or MCP tool.
import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var errManual = errors.New("配置文件结构特殊、存在同名项目或不可安全合并，请在 Agent 接入页复制配置手动添加")

func insertYAML(previous []byte, snippet string) ([]byte, error) {
	if bytes.Contains(previous, []byte("mcp-meadowvm")) || bytes.Contains(previous, []byte("meadowvm")) {
		return nil, errManual
	}
	// Only accept the block list produced by Harness. Do not try to parse
	// arbitrary YAML (including expressions and multiple documents).
	hasList := false
	for _, line := range strings.Split(string(previous), "\n") {
		raw := strings.TrimRight(line, " \r")
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		if strings.HasPrefix(raw, "  ") && hasList {
			continue
		}
		if !strings.HasPrefix(raw, "- id: ") && raw != "- insert:" {
			return nil, errManual
		}
		hasList = true
	}
	text := string(previous)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text + snippet + "\n"), nil
}

// Reject duplicate configuration keys rather than silently dropping entries.
func uniqueJSON(d *json.Decoder, depth int) error {
	if depth > 64 {
		return errManual
	}
	t, err := d.Token()
	if err != nil {
		return errManual
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			name, ok := key.(string)
			if e != nil || !ok || seen[name] {
				return errManual
			}
			seen[name] = true
			if e = uniqueJSON(d, depth+1); e != nil {
				return e
			}
		}
		if t, e := d.Token(); e != nil || t != json.Delim('}') {
			return errManual
		}
	case json.Delim('['):
		for d.More() {
			if e := uniqueJSON(d, depth+1); e != nil {
				return e
			}
		}
		if t, e := d.Token(); e != nil || t != json.Delim(']') {
			return errManual
		}
	}
	return nil
}
func insertJSON(previous []byte, snippet string) ([]byte, error) {
	if len(bytes.TrimSpace(previous)) == 0 {
		return []byte(snippet + "\n"), nil
	}
	d := json.NewDecoder(bytes.NewReader(previous))
	d.UseNumber()
	if uniqueJSON(d, 0) != nil {
		return nil, errManual
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, errManual
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(previous, &config) != nil || config == nil {
		return nil, errManual
	}
	servers := map[string]json.RawMessage{}
	if v, ok := config["mcpServers"]; ok {
		if json.Unmarshal(v, &servers) != nil || servers == nil {
			return nil, errManual
		}
	}
	var add map[string]map[string]json.RawMessage
	if json.Unmarshal([]byte(snippet), &add) != nil || add["mcpServers"]["meadowvm"] == nil {
		return nil, errManual
	}
	if _, ok := servers["meadowvm"]; ok {
		return nil, errManual
	}
	servers["meadowvm"] = add["mcpServers"]["meadowvm"]
	updated, err := json.Marshal(servers)
	if err != nil {
		return nil, err
	}
	config["mcpServers"] = updated
	result, err := json.MarshalIndent(config, "", "  ")
	return append(result, '\n'), err
}

func Install(home, exe, id string) (string, error) {
	var target string
	switch id {
	case "antigravity":
		target = filepath.Join(home, ".gemini", "config", "mcp_config.json")
	case "deepseek":
		target = filepath.Join(home, ".dsh", "profiles", "desktop", "cordis.patch.yml")
	default:
		return "", errors.New("此命令只用于 deepseek 或 antigravity，其他客户端请使用官方 mcp add 命令")
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\r\n") {
		return "", errManual
	}
	dir := filepath.Dir(target)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return "", errors.New("请先打开一次客户端，确认配置目录存在且不是符号链接")
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errManual
	}
	var snippet string
	for _, p := range Profiles(exe) {
		if p.ID == id {
			snippet = p.Snippet
		}
	}
	old, err := os.Lstat(target)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	var previous []byte
	if exists {
		if !old.Mode().IsRegular() || old.Mode().Perm()&0022 != 0 || old.Size() > 2<<20 || old.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || old.Sys().(*syscall.Stat_t).Nlink != 1 {
			return "", errManual
		}
		previous, err = os.ReadFile(target)
		if err != nil {
			return "", err
		}
	}
	var next []byte
	if id == "deepseek" {
		next, err = insertYAML(previous, snippet)
	} else {
		next, err = insertJSON(previous, snippet)
	}
	if err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(dir, ".meadowvm-new-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(next); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if !exists {
		return "", os.Link(temp.Name(), target)
	}
	backup, err := os.CreateTemp(dir, ".meadowvm-original-*")
	if err != nil {
		return "", err
	}
	if _, err = backup.Write(previous); err == nil {
		err = backup.Sync()
	}
	closeErr = backup.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	current, err := os.Lstat(target)
	if err != nil || !os.SameFile(old, current) {
		return "", errManual
	}
	now, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(previous, now) {
		return "", errManual
	}
	if err = os.Rename(temp.Name(), target); err != nil {
		return "", fmt.Errorf("配置未替换: %w", err)
	}
	return backup.Name(), nil
}
