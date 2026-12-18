package agents

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestConnectPreservesSettings(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ id, path, old string }{
		{"antigravity", ".gemini/config/mcp_config.json", `{"mcpServers":{"other":{"args":["a","b"]}},"future":9007199254740993}`},
		{"deepseek", ".dsh/profiles/desktop/cordis.patch.yml", "# user comment\n- id: foo\n  config:\n    color: blue"},
	} {
		target := filepath.Join(home, test.path)
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(target, []byte(test.old), 0600); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(home, "Space and ' quote", "meadowvm")
		backup, err := Install(home, exe, test.id)
		if err != nil {
			t.Fatal(err)
		}
		orig, err := os.ReadFile(backup)
		if err != nil || string(orig) != test.old {
			t.Fatal("backup mismatch")
		}
		got, _ := os.ReadFile(target)
		if !bytes.Contains(got, []byte("--client")) || !bytes.Contains(got, []byte(exe)) {
			t.Fatal("missing arguments")
		}
		if test.id == "deepseek" && !bytes.HasPrefix(got, orig) {
			t.Fatal("lost original YAML")
		}
		if test.id == "antigravity" && (!json.Valid(got) || !bytes.Contains(got, []byte("9007199254740993")) || !bytes.Contains(got, []byte("other"))) {
			t.Fatal("lost original JSON")
		}
		if _, err = Install(home, exe, test.id); err == nil {
			t.Fatal("duplicate")
		}
		if after, _ := os.ReadFile(target); !bytes.Equal(got, after) {
			t.Fatal("overwrote existing config")
		}
	}
}
func TestInvalidMerge(t *testing.T) {
	for _, v := range []string{`{"mcpServers":1}`, `{"a":1,"a":2}`, `null`, `[]`, `{"mcpServers":{"meadowvm":{}}}`, `{}{}`} {
		if _, err := insertJSON([]byte(v), `{"mcpServers":{"meadowvm":{}}}`); err == nil {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"[]", "---", "configuration:", "- id: a\n...", "- id: mcp-meadowvm"} {
		if _, err := insertYAML([]byte(v), "patch"); err == nil {
			t.Fatal(v)
		}
	}
}
