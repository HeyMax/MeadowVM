package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"meadowvm/internal/cloud"
	"meadowvm/internal/meadow"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type proposalLab struct{ *cloud.Manager }

func (p proposalLab) State() cloud.State {
	s := p.Manager.State()
	// Test approval boundaries independently from access to macOS sysctl,
	// local RAM size and the presence of a hypervisor in CI.
	s.Host = cloud.Host{Arch: "arm64", CPUs: 4, MemoryMiB: 8192, FreeDiskGiB: 32}
	return s
}

func TestAgentBoundary(t *testing.T) {
	m, err := cloud.Open(t.TempDir() + "/private")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	a := New(m, "127.0.0.1:17942", cloud.Token(32))
	a.assistant.Close()
	a.assistant = meadow.New(proposalLab{m})
	defer a.Close()
	browser := a.exchange(a.ticket())
	invoke := func(name, token, stringBody string, local bool) (int, string) {
		method := "POST"
		if stringBody == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "http://"+a.Host+"/api/agents"+name, strings.NewReader(stringBody))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-MeadowVM-CSRF", a.csrf)
		r.Header.Set("Content-Type", "application/json")
		if local {
			r.RemoteAddr = "local-cli"
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if bytes.Contains(w.Body.Bytes(), []byte(a.Key)) {
			t.Error("leaked server key")
		}
		return w.Code, w.Body.String()
	}
	if code, _ := invoke("", "bogus", "", false); code != 401 {
		t.Fatal(code)
	}
	ask := fmt.Sprintf(`{"client":"codex","tool":"environment_propose","request":{"action":"create","name":"testplan","imageId":%q}}`, m.State().Images[0].ID)
	for _, bad := range []string{strings.Replace(ask, "create", "delete", 1), strings.Replace(ask, "codex", "unknown", 1), strings.Replace(ask, "testplan", "../path", 1), strings.Replace(ask, "\"name\"", "\"command\"", 1)} {
		if code, _ := invoke("/event", a.Key, bad, true); code == 200 {
			t.Fatal("bad request allowed", bad)
		}
	}
	for _, auth := range []struct {
		token string
		local bool
	}{{browser, false}, {browser, true}, {a.Key, false}} {
		if code, _ := invoke("/event", auth.token, ask, auth.local); code != 409 {
			t.Fatalf("wrong boundary %d", code)
		}
	}
	plan := func() string {
		t.Helper()
		code, data := invoke("/event", a.Key, ask, true)
		var result struct {
			RequestID string
			Status    string
		}
		if code != 200 || json.Unmarshal([]byte(data), &result) != nil || result.Status != "pending" || result.RequestID == "" {
			t.Fatal(code, data)
		}
		return result.RequestID
	}
	id := plan()
	code, data := invoke("", browser, "", false)
	if code != 200 || !strings.Contains(data, id) || strings.Contains(data, "conversation") || strings.Contains(data, "external-") {
		t.Fatal("unsafe or missing plan")
	}
	if len(m.State().Instances) != 0 {
		t.Fatal("applied before review")
	}
	decision := `{"id":"` + id + `"}`
	if code, _ := invoke("/confirm", a.Key, decision, true); code != 409 {
		t.Fatal("CLI self-approval")
	}
	if code, _ := invoke("/confirm", browser, strings.Replace(decision, "}", `,"cpus":4}`, 1), false); code != 409 {
		t.Fatal("modified confirmation")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, _ := invoke("/cancel", browser, decision, false); code == 200 {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("not single-use")
	}
	if code, _ := invoke("/confirm", browser, decision, false); code != 409 {
		t.Fatal("replay")
	}
	status := `{"client":"codex","tool":"environment_request_status","id":"` + id + `"}`
	if code, res := invoke("/event", a.Key, status, true); code != 200 || !strings.Contains(res, "cancelled") {
		t.Fatal(code, res)
	}
	if code, _ := invoke("/event", a.Key, strings.Replace(status, "codex", "deepseek", 1), true); code != 409 {
		t.Fatal("cross-label lookup")
	}
	id = plan()
	a.agents.records[id].ExpiresAt = time.Now().Add(-time.Minute)
	if code, _ := invoke("/confirm", browser, `{"id":"`+id+`"}`, false); code != 409 {
		t.Fatal("expired approval")
	}
	if len(m.State().Instances) > 0 {
		t.Fatal("unexpected VM")
	}
}
