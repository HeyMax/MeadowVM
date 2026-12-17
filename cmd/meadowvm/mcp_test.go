package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivileges(t *testing.T) {
	for _, test := range []struct {
		args string
		n    int
	}{{"", 1}, {"--manage", 4}, {"--desktop v-123456789abc", 4}, {"--manage --desktop v-abcdef012345", 7}} {
		args := strings.Fields(test.args)
		req := `{"jsonrpc":"2.0","method":"initialize","id":1}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","method":"tools/list","id":2}
{"jsonrpc":"2.0","method":"tools/call","id":3,"params":{"name":"unsupported"}}
`
		var out bytes.Buffer
		if err := serveMCP(args, strings.NewReader(req), &out); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 3 {
			t.Fatal(lines)
		}
		var answer struct {
			Result struct {
				Tools   []object
				IsError bool
			}
		}
		if json.Unmarshal([]byte(lines[1]), &answer) != nil || len(answer.Result.Tools) != test.n {
			t.Fatal(lines[1])
		}
		if json.Unmarshal([]byte(lines[2]), &answer) != nil || !answer.Result.IsError {
			t.Fatal(lines[2])
		}
	}
	if _, err := parseScope([]string{"--desktop"}); err == nil {
		t.Fatal("missing id")
	}
}
