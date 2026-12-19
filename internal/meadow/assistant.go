package meadow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"meadowvm/internal/brain"
	"meadowvm/internal/cloud"
	"meadowvm/internal/tinyllm"
)

type Backend interface {
	State() cloud.State
	Create(cloud.Request) (cloud.Instance, error)
	Action(string, string) error
	Snapshot(string, string, string) error
	Backup(string, string) error
	Configure(string, cloud.Config) error
	Volume(string, string, string, string, int) (cloud.Volume, error)
}
type Link struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}
type Preview struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Details      []string  `json:"details"`
	ConfirmLabel string    `json:"confirmLabel"`
	ExpiresAt    time.Time `json:"expiresAt"`
}
type Reply struct {
	Conversation string   `json:"conversation"`
	Provider     string   `json:"provider,omitempty"`
	Kind         string   `json:"kind"`
	Text         string   `json:"text"`
	Plan         *Preview `json:"plan,omitempty"`
	Links        []Link   `json:"links,omitempty"`
	Suggestions  []string `json:"suggestions,omitempty"`
	Job          string   `json:"job,omitempty"`
}
type Message struct {
	Text          string `json:"text"`
	Conversation  string `json:"conversation,omitempty"`
	InstanceID    string `json:"instanceId,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Detached      bool   `json:"detached,omitempty"`
	RemoteConsent bool   `json:"remoteConsent,omitempty"`
}
type Decision struct {
	Conversation string `json:"conversation"`
	PlanID       string `json:"planId"`
}
type proposal struct {
	preview Preview
	intent  Intent
	request cloud.Request
	before  cloud.Instance
	steps   []string
}
type thread struct {
	owner, id, focus string
	active           time.Time
	pending          *proposal
	choice           *Intent
	busy             bool
}
type job struct {
	owner   string
	reply   Reply
	expires time.Time
}
type Assistant struct {
	backend       Backend
	mu            sync.Mutex
	conversations map[string]*thread
	jobs          map[string]*job
	models        chan struct{}
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
}

func New(b Backend) *Assistant {
	ctx, cancel := context.WithCancel(context.Background())
	return &Assistant{backend: b, conversations: map[string]*thread{}, jobs: map[string]*job{}, models: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
}
func (a *Assistant) Close() { a.cancel(); a.wg.Wait() }
func Providers() []brain.Provider {
	local := brain.Provider{ID: "local", Name: "离线指令", Available: true, Note: "本机解析常用操作，不加载模型，不联网。"}
	small := brain.Provider{ID: "tiny", Name: "本地 AI · Qwen", Available: tinyllm.Available(), Note: "按需运行小模型，结束后释放内存。"}
	if !small.Available {
		small.Note = "需要 llama.cpp 和单独下载的本地模型。"
	}
	return append([]brain.Provider{local, small}, brain.Providers()...)
}
func (a *Assistant) expire() {
	now := time.Now()
	for id, t := range a.conversations {
		if !t.busy && now.Sub(t.active) > 30*time.Minute {
			delete(a.conversations, id)
		}
	}
	for id, j := range a.jobs {
		if now.After(j.expires) {
			delete(a.jobs, id)
		}
	}
}
func reply(kind, text string, suggestions ...string) Reply {
	return Reply{Kind: kind, Text: text, Suggestions: suggestions}
}
func fail(text string) Reply                  { return reply("failed", text) }
func answer(text string, links ...Link) Reply { return Reply{Kind: "answer", Text: text, Links: links} }
func (a *Assistant) Chat(ctx context.Context, owner string, q Message) (Reply, error) {
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" || !utf8.ValidString(q.Text) || utf8.RuneCountInString(q.Text) > 900 {
		return Reply{}, errors.New("请把本次需求控制在 1–900 字")
	}
	if q.Detached && q.InstanceID != "" {
		return Reply{}, errors.New("主机上下文冲突，请重试")
	}
	if q.Provider == "" {
		q.Provider = "local"
	}
	a.mu.Lock()
	a.expire()
	t := a.conversations[q.Conversation]
	if q.Conversation == "" {
		if len(a.conversations) >= 256 {
			a.mu.Unlock()
			return Reply{}, errors.New("当前会话过多，请稍后再试")
		}
		t = &thread{id: cloud.Token(16), owner: owner}
		a.conversations[t.id] = t
	}
	if t == nil || t.owner != owner {
		a.mu.Unlock()
		return Reply{}, errors.New("对话已过期，请新建对话")
	}
	if t.busy {
		a.mu.Unlock()
		return Reply{}, errors.New("上一条需求仍在处理")
	}
	t.busy = true
	t.active = time.Now()
	var prior *Intent
	if t.pending != nil && time.Now().Before(t.pending.preview.ExpiresAt) {
		p := t.pending.intent
		prior = &p
	}
	choice, focus := t.choice, t.focus
	if q.Detached {
		t.focus, focus = "", ""
		// Keep an unconfirmed creation draft, never inherit a previous machine.
		if prior != nil && prior.Target != "" {
			prior = nil
		}
		if choice != nil && choice.Target != "" {
			choice = nil
		}
	}
	t.pending = nil
	t.choice = nil
	a.mu.Unlock()
	defer func() { a.mu.Lock(); t.busy = false; a.mu.Unlock() }()
	state := a.backend.State()
	if q.InstanceID != "" {
		if _, ok := byID(state, q.InstanceID); !ok {
			return Reply{}, errors.New("当前实例已不存在，请先移除上下文")
		}
		focus = q.InstanceID
	}
	i, err := a.understand(ctx, q, state, prior)
	if err != nil {
		return Reply{}, err
	}
	if ctx.Err() != nil {
		return Reply{}, ctx.Err()
	}
	if prior != nil && (i.Action == "edit" || i.Action == "unknown" && (i.Memory != 0 || i.CPUs != 0 || i.Disk != 0)) {
		if i.System != "" && i.System != prior.System && prior.Action == "create" && has(normalize(q.Text), "换成", "改为", "改成", "instead") {
			prior.System = i.System
			prior.image = ""
		}
		i = merge(*prior, i)
	}
	if choice != nil {
		explicit := recognizedTarget(q.Text, state)
		if len(explicit) == 1 && (i.Action == "unknown" || normalize(q.Text) == explicit[0].Name) {
			i = *choice
			i.Target = explicit[0].ID
			focus = i.Target
		}
		if (choice.Action == "create" || choice.Action == "volume" || choice.Action == "resize") && (i.System != "" || i.Memory != 0 || i.CPUs != 0 || i.Disk != 0 || i.Name != "") && (i.Action == "unknown" || i.Action == "edit" || i.Action == "resize" || i.Action == "create" && choice.System == "") {
			i = merge(*choice, i)
		}
	}
	r, plan, selected, clarification := planFor(state, q.Text, i, focus, prior, q.Detached)
	r.Conversation = t.id
	r.Provider = q.Provider
	a.mu.Lock()
	t.pending = plan
	t.choice = clarification
	if selected != "" {
		t.focus = selected
	} else if q.InstanceID != "" {
		t.focus = q.InstanceID
	}
	if i.Action == "cancel" {
		t.pending = nil
		t.choice = nil
	}
	a.mu.Unlock()
	return r, nil
}

var secret = regexp.MustCompile("(?i)(?:sk-[a-z0-9_-]{12,}|gh[pousr]_[a-z0-9_-]{12,}|-----BEGIN|bearer[ ]+|password[ ]*[:=]|密码[：:=]|token[=：:]|/Users/|/home/|C:\\\\Users)")

func (a *Assistant) understand(ctx context.Context, q Message, s cloud.State, prior *Intent) (Intent, error) {
	sText := normalize(q.Text)
	rule := offline(q.Text, prior)
	if q.Provider == "local" || rule.Action == "access" || rule.Action == "fleet" {
		return rule, nil
	}
	var choice brain.Provider
	for _, p := range Providers() {
		if p.ID == q.Provider {
			choice = p
			break
		}
	}
	if !choice.Available {
		return Intent{}, errors.New("所选模型未就绪。可切换到离线指令，或检查模型配置。")
	}
	if choice.Remote && !q.RemoteConsent {
		return Intent{}, errors.New("需要先确认将当前需求发给所选外部模型")
	}
	if secret.MatchString(q.Text) {
		return Intent{}, errors.New("可能含有凭据或本地路径，请移除后再试")
	}
	if guardIntent(sText) != "" {
		return rule, nil
	}
	select {
	case a.models <- struct{}{}:
		defer func() { <-a.models }()
	default:
		return Intent{}, errors.New("当前有模型请求正在处理，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	// No guest content, SSH command, serial output, user hostname or raw prior turns are sent.
	prompt := systemPrompt + fmt.Sprintf("\n当前实例数量 %d，架构 %s。", len(s.Instances), s.Host.Arch)
	if prior != nil {
		prompt += fmt.Sprintf("有待确认草案，动作 %s，目标系统 %s。修改草案时动作写 edit。", prior.Action, prior.System)
	}
	var raw json.RawMessage
	var err error
	if q.Provider == "tiny" {
		raw, err = tinyllm.Parse(ctx, prompt, q.Text, schema())
	} else {
		raw, err = brain.Parse(ctx, q.Provider, prompt, q.Text, schema())
	}
	if err != nil {
		return Intent{}, err
	}
	var model Intent
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&model) != nil || !slices.Contains(actions, model.Action) || !slices.Contains(systems, model.System) {
		return Intent{}, errors.New("模型的建议不在支持范围内，本次没有操作")
	}
	// A proposed name or target must actually appear in the user's text.
	for _, val := range []string{model.Target, model.Name, model.Label} {
		if len(val) > 160 || val != "" && !strings.Contains(sText, strings.ToLower(val)) {
			model.Target = ""
			model.Name = ""
			model.Label = ""
			break
		}
	}
	if rule.Action == "unknown" && model.Action == "create" && model.System == "" && rule.System == "" {
		model.Action = "unknown"
	}
	if rule.Action != "unknown" && rule.Action != "help" {
		// A model cannot upgrade a read-only question, swap an explicit operation or
		// silently override numbers. Its inferred meaning fills gaps in the parser.
		model.Action = rule.Action
	} else if rule.Action == "help" || has(sText, "?", "吗", "怎么", "能否", "是否", "可不可以", "能不能") {
		model.Action = "help"
	}
	if rule.Action == "edit" && rule.System == "" {
		model.System = ""
	}
	if rule.Name == "" && !has(sText, "名为", "命名", "叫", "取名", "name ", "named ") {
		model.Name = ""
	}
	if rule.Label == "" && !has(sText, "名为", "命名", "叫", "取名", "name ", "named ") {
		model.Label = ""
	}
	if model.Target != "" {
		allowed := false
		for _, v := range recognizedTarget(q.Text, s) {
			if v.Name == model.Target || v.ID == model.Target {
				allowed = true
			}
		}
		if !allowed {
			model.Target = ""
		}
	}
	if rule.Action == "edit" && rule.Target == "" {
		model.Target = ""
	}
	model = merge(model, rule)
	if rule.CPUs == 0 && !has(sText, "核", "cpu", "core") {
		model.CPUs = 0
	}
	if rule.Memory == 0 && !has(sText, "内存", "ram", "gb", "gib", "memory") {
		model.Memory = 0
	}
	if rule.Disk == 0 && !has(sText, "盘", "disk", "storage") {
		model.Disk = 0
	}
	return model, nil
}
func (a *Assistant) Decision(owner string, d Decision, confirm bool) (Reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expire()
	t := a.conversations[d.Conversation]
	if t == nil || t.owner != owner || t.busy || t.pending == nil || t.pending.preview.ID != d.PlanID {
		return Reply{}, errors.New("该方案已失效、取消或执行，请重新描述需求")
	}
	p := t.pending
	t.pending = nil
	t.active = time.Now()
	if !confirm {
		return Reply{Kind: "answer", Text: "方案已取消，没有改动。", Conversation: t.id}, nil
	}
	if time.Now().After(p.preview.ExpiresAt) {
		return Reply{}, errors.New("方案已过期，请重新生成")
	}
	if len(a.jobs) >= 512 {
		return Reply{}, errors.New("任务过多，请稍后重试")
	}
	if a.ctx.Err() != nil {
		return Reply{}, errors.New("服务正在关闭")
	}
	if err := recheck(a.backend.State(), p); err != nil {
		return Reply{}, err
	}
	id := cloud.Token(16)
	r := Reply{Conversation: t.id, Job: id, Kind: "accepted", Text: "已确认，正在执行「" + p.preview.Title + "」。"}
	j := &job{owner: owner, reply: r, expires: time.Now().Add(2 * time.Hour)}
	a.jobs[id] = j
	a.wg.Add(1)
	go func() { defer a.wg.Done(); a.run(t, p, j) }()
	return r, nil
}
func (a *Assistant) Status(owner, id string) (Reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := a.jobs[id]
	if j == nil || owner != j.owner || time.Now().After(j.expires) {
		return Reply{}, errors.New("任务不存在或已过期")
	}
	return j.reply, nil
}
