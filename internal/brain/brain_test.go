package brain

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

var schema = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","help"]}},"required":["action"],"additionalProperties":false}`)

type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func mock(fn transport) *http.Client {
	return &http.Client{Transport: fn, CheckRedirect: client.CheckRedirect}
}
func parseWith(c *http.Client, name string) (json.RawMessage, error) {
	return parse(context.Background(), c, name, "system", "synthetic", schema)
}
func TestOfflineDefault(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("MEADOWVM_MODEL", "")
	t.Setenv("MEADOWVM_OLLAMA_MODEL", "")
	c := mock(func(*http.Request) *http.Response { t.Fatal("unexpected request"); return nil })
	for _, p := range []string{"", "codex", "unknown", "openai", "ollama"} {
		if _, err := parseWith(c, p); err == nil {
			t.Fatalf("%s: expected rejection", p)
		}
	}
	t.Setenv("OPENAI_API_KEY", "test-secret")
	if _, err := parseWith(c, "openai"); err == nil {
		t.Fatal("missing model")
	}
	t.Setenv("MEADOWVM_MODEL", "synthetic")
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := parseWith(c, "openai"); err == nil {
		t.Fatal("missing key")
	}
	t.Setenv("OPENAI_API_KEY", "test-secret")
	if _, err := parseWith(c, ""); err == nil {
		t.Fatal("implicit provider")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := parse(ctx, c, "openai", "sys", "text", schema); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	providers := Providers()
	if len(providers) != 3 || providers[0].ID != "apple" || providers[1].ID != "ollama" || providers[1].Remote || providers[2].ID != "openai" || !providers[2].Remote {
		t.Fatalf("providers: %+v", providers)
	}
	if client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("proxy configuration can change model destination")
	}
}
func TestOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-secret")
	t.Setenv("MEADOWVM_MODEL", "synthetic")
	t.Setenv("OPENAI_BASE_URL", "https://attacker.invalid/")
	calls := 0
	c := mock(func(r *http.Request) *http.Response {
		calls++
		if r.Method != "POST" || r.URL.String() != responsesURL || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Fatal("unexpected OpenAI request")
		}
		var b map[string]any
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
			t.Fatal(e)
		}
		format := b["text"].(map[string]any)["format"].(map[string]any)
		if b["store"] != false || b["stream"] != false || b["tool_choice"] != "none" || len(b["tools"].([]any)) != 0 || b["input"] != "synthetic" || b["instructions"] != "system" || format["strict"] != true || format["type"] != "json_schema" || b["model"] != "synthetic" {
			t.Fatal("unexpected request body")
		}
		return response(200, `{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"action\":\"list\"}"}]}]}`)
	})
	got, e := parseWith(c, "openai")
	if e != nil || calls != 1 || string(got) != `{"action":"list"}` {
		t.Fatal(string(got), e)
	}
}
func TestNoRedirectOrLeak(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-secret")
	t.Setenv("MEADOWVM_MODEL", "synthetic")
	for _, status := range []int{307, 401, 403, 429, 500} {
		called := 0
		c := mock(func(*http.Request) *http.Response {
			called++
			r := response(status, "test-secret")
			r.Header.Set("Location", "https://unexpected.invalid")
			return r
		})
		_, e := parseWith(c, "openai")
		if e == nil || called != 1 || strings.Contains(e.Error(), "test-secret") {
			t.Fatalf("status %d: %v calls %d", status, e, called)
		}
	}
	for _, body := range []string{`{"status":"completed","output":[{"type":"function_call"}]}`, `{"status":"incomplete"}`, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal"}]}]}`, strings.Repeat(" ", maxResponse+10)} {
		c := mock(func(*http.Request) *http.Response { return response(200, body) })
		if _, err := parseWith(c, "openai"); err == nil {
			t.Fatal("unsafe or oversized response accepted")
		}
	}
}
func TestOllama(t *testing.T) {
	t.Setenv("MEADOWVM_OLLAMA_MODEL", "fixture")
	t.Setenv("OPENAI_API_KEY", "test-secret")
	t.Setenv("OLLAMA_HOST", "https://attacker.invalid")
	calls := 0
	c := mock(func(r *http.Request) *http.Response {
		calls++
		if r.URL.Host != "127.0.0.1:11434" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected host or credentials")
		}
		if r.URL.Path == "/api/tags" && r.Method == "GET" {
			return response(200, `{"models":[{"name":"fixture:latest"}]}`)
		}
		var b map[string]any
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
			t.Fatal(e)
		}
		if r.URL.Path != "/api/chat" || b["model"] != "fixture:latest" || b["keep_alive"] != float64(0) || len(b["tools"].([]any)) != 0 || b["stream"] != false || b["format"] == nil {
			t.Fatal("unexpected Ollama request")
		}
		return response(200, `{"done":true,"message":{"role":"assistant","content":"{\"action\":\"help\"}"}}`)
	})
	if _, err := parseWith(c, "ollama"); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	for _, body := range []string{`{"models":[]}`, `{"models":[{"name":"fixture:latest","remote_host":"https://unexpected.invalid"}]}`, `{"models":[{"name":"fixture:latest","remote_model":"cloud"}]}`} {
		c := mock(func(r *http.Request) *http.Response {
			if r.URL.Path != "/api/tags" {
				t.Fatal("sent user text without local model")
			}
			return response(200, body)
		})
		if _, err := parseWith(c, "ollama"); err == nil {
			t.Fatal("accepted remote model")
		}
	}
}
func TestJSON(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", "hello {}", "{} trailing", "{} {}", `{"a":1,"a":2}`, `{"action":1,"Action":2}`, string([]byte{255}), strings.Repeat(" ", maxObject+1)} {
		if _, err := object(raw); err == nil {
			t.Fatal("non-object accepted")
		}
	}
}
