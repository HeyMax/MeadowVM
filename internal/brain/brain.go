// Package brain turns one already-redacted user request into untrusted JSON.
// It does not select a provider automatically, access VM state or run actions.
// The caller still validates every field and asks for user confirmation.
package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Provider struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Remote    bool   `json:"remote"`
	Note      string `json:"note"`
}

const (
	responsesURL = "https://api.openai.com/v1/responses"
	ollamaURL    = "http://127.0.0.1:11434"
	maxResponse  = 2 << 20
	maxObject    = 64 << 10
)

// No base-URL override, redirect, proxy discovery, auth-file lookup or cookies.
// The local endpoint is a literal IPv4 loopback address, never a DNS name.
var client = &http.Client{
	Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 6 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)

func config(id string) (model, key string, ok bool) {
	switch id {
	case "openai":
		model = os.Getenv("MEADOWVM_MODEL")
		key = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		ok = key != "" && !strings.ContainsAny(key, "\r\n") && modelName.MatchString(model)
	case "ollama":
		model = os.Getenv("MEADOWVM_OLLAMA_MODEL")
		ok = modelName.MatchString(model) && !strings.Contains(strings.ToLower(model), "cloud")
	}
	return
}

// Providers is called when the user opens the assistant, not at startup.
// Neither the local daemon nor the OpenAI API is probed here.
func Providers() []Provider {
	_, _, api := config("openai")
	_, _, local := config("ollama")
	ollama := Provider{ID: "ollama", Name: "Ollama", Available: local, Note: "请先安装本地模型并设置 MEADOWVM_OLLAMA_MODEL，不能使用云模型。"}
	if local {
		ollama.Note = "仅连接 127.0.0.1:11434。检查本地模型，推理后请求卸载。"
	}
	openai := Provider{ID: "openai", Name: "OpenAI API", Available: api, Remote: true, Note: "请设置 OPENAI_API_KEY 和 MEADOWVM_MODEL。"}
	if api {
		openai.Note = "仅本次请求和脱敏上下文将发送至 OpenAI，可能产生 API 费用。"
	}
	return []Provider{appleProvider(), ollama, openai}
}

var invalid = errors.New("模型未返回可用的结构化结果，请换一种说法。")

// Parse requires an explicit provider on every request. No fallback is made.
func Parse(ctx context.Context, provider, instructions, userText string, schema json.RawMessage) (json.RawMessage, error) {
	return parse(ctx, client, provider, instructions, userText, schema)
}

func parse(ctx context.Context, c *http.Client, provider, instructions, userText string, schema json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var shape struct {
		Type string `json:"type"`
	}
	if len(schema) > maxObject || json.Unmarshal(schema, &shape) != nil || shape.Type != "object" ||
		!utf8.Valid(schema) || !utf8.ValidString(instructions) || !utf8.ValidString(userText) ||
		len(instructions)+len(userText) > maxObject || strings.TrimSpace(userText) == "" {
		return nil, errors.New("请求为空、过长或结构定义无效。")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	model, key, ready := config(provider)
	var text string
	var err error
	switch provider {
	case "apple":
		text, err = appleParse(ctx, instructions, userText, schema)
	case "ollama":
		if !ready {
			return nil, errors.New("请设置 MEADOWVM_OLLAMA_MODEL，仅支持已安装的本地模型。")
		}
		text, err = ollama(ctx, c, model, instructions, userText, schema)
	case "openai":
		if !ready {
			return nil, errors.New("请先配置 OPENAI_API_KEY 和 MEADOWVM_MODEL。")
		}
		text, err = responses(ctx, c, model, key, instructions, userText, schema)
	default:
		return nil, errors.New("未选择可用的意图解析模型。")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return object(text)
}

// Do not scrape JSON out of model prose, code fences, multiple documents or
// an object with ambiguous duplicate fields.
func object(text string) (json.RawMessage, error) {
	if len(text) > maxObject || !utf8.ValidString(text) {
		return nil, invalid
	}
	raw := bytes.TrimSpace([]byte(text))
	if !json.Valid(raw) || raw[0] != '{' {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	seen := map[string]bool{}
	for dec.More() {
		k, e := dec.Token()
		name, ok := k.(string)
		name = strings.ToLower(name)
		if e != nil || !ok || name == "" || seen[name] {
			return nil, invalid
		}
		seen[name] = true
		var val json.RawMessage
		if dec.Decode(&val) != nil {
			return nil, invalid
		}
	}
	return raw, nil
}

// Attacker-controlled response text and low-level network errors may contain
// secrets or user input. Only safe, stable error descriptions reach the UI.
func exchange(ctx context.Context, c *http.Client, url, key string, payload, response any) error {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return invalid
		}
		method = http.MethodPost
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return invalid
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if key == "" {
			return errors.New("无法连接本机 Ollama，请先启动本地服务。")
		}
		return errors.New("无法连接 OpenAI 官方 API，请检查网络。")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case 401, 403:
			return errors.New("模型服务拒绝访问，请检查凭据和使用权限。")
		case 429:
			return errors.New("模型请求受限，请检查配额或稍后重试。")
		default:
			return fmt.Errorf("模型服务请求失败（HTTP %d），请检查模型和配置。", resp.StatusCode)
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || !utf8.Valid(data) || json.Unmarshal(data, response) != nil {
		return invalid
	}
	return nil
}

func responses(ctx context.Context, c *http.Client, model, key, instructions, user string, schema json.RawMessage) (string, error) {
	payload := map[string]any{
		"model": model, "instructions": instructions, "input": user, "store": false, "stream": false,
		"tools": []any{}, "tool_choice": "none", "max_output_tokens": 2048,
		"text": map[string]any{"format": map[string]any{"type": "json_schema", "name": "meadow_intent", "strict": true, "schema": schema}},
	}
	var reply struct {
		Status string
		Output []struct {
			Type, Role, Status string
			Content            []struct{ Type, Text string }
		}
	}
	if err := exchange(ctx, c, responsesURL, key, payload, &reply); err != nil {
		return "", err
	}
	if reply.Status != "completed" {
		return "", invalid
	}
	var result string
	for _, item := range reply.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 || result != "" ||
			(item.Status != "" && item.Status != "completed") || item.Content[0].Type != "output_text" || item.Content[0].Text == "" {
			return "", invalid
		}
		result = item.Content[0].Text
	}
	return result, nil
}

type modelOrigin struct {
	RemoteHost  string `json:"remote_host"`
	RemoteModel string `json:"remote_model"`
}

func ollama(ctx context.Context, c *http.Client, model, instructions, user string, schema json.RawMessage) (string, error) {
	// A loopback Ollama daemon may also proxy remote models. Require an exact
	// installed local model before sending any client text. Never request a pull.
	var inventory struct {
		Models []struct {
			modelOrigin
			Name, Model string
		}
	}
	if err := exchange(ctx, c, ollamaURL+"/api/tags", "", nil, &inventory); err != nil {
		return "", err
	}
	if !strings.Contains(model[strings.LastIndexByte(model, '/')+1:], ":") {
		model += ":latest"
	}
	found := false
	for _, entry := range inventory.Models {
		if entry.Name != model && entry.Model != model {
			continue
		}
		if entry.modelOrigin != (modelOrigin{}) || found || strings.Contains(strings.ToLower(entry.Name+entry.Model), "cloud") {
			return "", errors.New("Ollama 模型无法确认为本地模型。")
		}
		found = true
	}
	if !found {
		return "", errors.New("未找到指定的本地 Ollama 模型，请先自行安装。")
	}
	payload := map[string]any{
		"model": model, "stream": false, "format": schema, "keep_alive": 0, "tools": []any{},
		"messages": []map[string]string{{"role": "system", "content": instructions}, {"role": "user", "content": user}},
		"options":  map[string]any{"temperature": 0, "num_predict": 1024},
	}
	var reply struct {
		modelOrigin
		Done       bool
		DoneReason string `json:"done_reason"`
		Message    struct {
			Role, Content string
			ToolCalls     []json.RawMessage `json:"tool_calls"`
		}
	}
	if err := exchange(ctx, c, ollamaURL+"/api/chat", "", payload, &reply); err != nil {
		return "", err
	}
	if reply.modelOrigin != (modelOrigin{}) || !reply.Done || reply.DoneReason == "length" || reply.Message.Role != "assistant" || len(reply.Message.ToolCalls) != 0 {
		return "", invalid
	}
	return reply.Message.Content, nil
}
