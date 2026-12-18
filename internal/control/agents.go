package control

import (
	"errors"
	"meadowvm/internal/agents"
	"meadowvm/internal/cloud"
	"meadowvm/internal/meadow"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// An in-memory queue shared by the local administrator's browser sessions.
// Only the Unix socket can post a proposal. MCP exposes no confirmation tool.
type agentHub struct {
	mu       sync.Mutex
	activity map[string]agents.Client
	records  map[string]*submission
}
type submission struct {
	meadow.Preview
	Client                          string `json:"client"`
	owner, conversation, job, state string
	removeAt                        time.Time
}
type agentEvent struct {
	Client  string                 `json:"client"`
	Tool    string                 `json:"tool"`
	Request meadow.ExternalRequest `json:"request,omitempty"`
	ID      string                 `json:"id,omitempty"`
}

func (h *agentHub) cleanup(now time.Time) {
	if h.records == nil {
		h.records = map[string]*submission{}
		h.activity = map[string]agents.Client{}
	}
	for id, p := range h.records {
		if !now.Before(p.removeAt) {
			delete(h.records, id)
			continue
		}
		if p.state == "pending" && !now.Before(p.ExpiresAt) {
			p.state = "expired"
		}
	}
}

func (a *API) agentRoutes(w http.ResponseWriter, r *http.Request, admin bool) {
	result, err := a.agentResult(r, admin)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	send(w, 200, result)
}

func (a *API) agentResult(r *http.Request, admin bool) (any, error) {
	path := r.URL.Path
	denied := errors.New("不允许的 Agent 请求")
	var event agentEvent
	switch {
	case r.Method == "GET" && (path == "/api/agents" || strings.HasPrefix(path, "/api/agents/jobs/")):
	case r.Method == "POST" && path == "/api/agents/event":
		if !admin || r.RemoteAddr != "local-cli" || body(r, &event) != nil || !agents.Valid(event.Client) {
			return nil, denied
		}
	case r.Method == "POST" && (path == "/api/agents/confirm" || path == "/api/agents/cancel"):
		var d struct {
			ID string `json:"id"`
		}
		if admin || body(r, &d) != nil || d.ID == "" {
			return nil, denied
		}
		event.ID = d.ID
	default:
		return nil, denied
	}
	h := &a.agents
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC()
	h.cleanup(now)
	if path == "/api/agents" {
		clients := agents.Clients()
		for idx, c := range clients {
			record := h.activity[c.ID]
			clients[idx].ConnectedAt = record.ConnectedAt
			clients[idx].CalledAt = record.CalledAt
			clients[idx].LastTool = record.LastTool
		}
		pending := []submission{}
		for _, v := range h.records {
			if v.state == "pending" {
				pending = append(pending, *v)
			}
		}
		sort.Slice(pending, func(i, j int) bool { return pending[i].ExpiresAt.Before(pending[j].ExpiresAt) })
		return map[string]any{"clients": clients, "proposals": pending}, nil
	}
	if job, ok := strings.CutPrefix(path, "/api/agents/jobs/"); ok {
		for _, p := range h.records {
			if p.job != "" && p.job == job {
				return a.assistant.Status(p.owner, p.job)
			}
		}
		return nil, denied
	}
	if path == "/api/agents/event" {
		entry := h.activity[event.Client]
		switch event.Tool {
		case "initialize":
			entry.ConnectedAt = &now
		case "environment_list", "environment_propose", "environment_request_status":
			entry.CalledAt = &now
			entry.LastTool = event.Tool
		default:
			return nil, denied
		}
		h.activity[event.Client] = entry
		switch event.Tool {
		case "environment_propose":
			count := 0
			for _, v := range h.records {
				if v.Client == event.Client && v.state == "pending" {
					count++
				}
			}
			if count >= 5 || len(h.records) >= 128 {
				return nil, errors.New("请先在 MeadowVM 控制台处理现有请求，或稍后重试")
			}
			owner := "external-" + cloud.Token(24)
			res, err := a.assistant.Propose(owner, event.Request)
			if err != nil {
				return nil, err
			}
			p := &submission{Preview: *res.Plan, Client: event.Client, owner: owner, conversation: res.Conversation, state: "pending", removeAt: now.Add(2 * time.Hour)}
			h.records[p.ID] = p
			return map[string]any{"requestId": p.ID, "status": "pending", "title": p.Title, "expiresAt": p.ExpiresAt, "message": "尚未执行。请用户在 MeadowVM 的 Agent 接入页审核。不要替用户确认。"}, nil
		case "environment_request_status":
			p := h.records[event.ID]
			if p == nil || p.Client != event.Client {
				return nil, denied
			}
			status := p.state
			if p.job != "" {
				res, e := a.assistant.Status(p.owner, p.job)
				if e != nil {
					return nil, denied
				}
				status = res.Kind
			}
			return map[string]string{"requestId": p.ID, "status": status}, nil
		}
		return map[string]bool{"ok": true}, nil
	}
	p := h.records[event.ID]
	if p == nil || p.state != "pending" {
		return nil, errors.New("该请求已失效或已处理，请刷新")
	}
	result, err := a.assistant.Decision(p.owner, meadow.Decision{Conversation: p.conversation, PlanID: p.ID}, path == "/api/agents/confirm")
	if err != nil {
		p.state = "failed"
		return nil, err
	}
	p.state = "cancelled"
	if result.Job != "" {
		p.state = "accepted"
		p.job = result.Job
	}
	result.Conversation = ""
	return result, nil
}
