package control

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"meadowvm/internal/cloud"
)

type batchBackend interface {
	State() cloud.State
	StartBatchItem(cloud.Instance, string) (<-chan error, error)
}

type batchItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}
type batchView struct {
	ID        string      `json:"id"`
	Action    string      `json:"action"`
	ExpiresAt time.Time   `json:"expiresAt"`
	Items     []batchItem `json:"items"`
	Done      bool        `json:"done"`
}
type batchEntry struct {
	batchView
	owner     string
	before    []cloud.Instance
	submitted time.Time
	remaining int
}
type batchService struct {
	mu      sync.Mutex
	entries map[string]*batchEntry
	backend batchBackend
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func newBatches(backend batchBackend) *batchService {
	ctx, cancel := context.WithCancel(context.Background())
	return &batchService{backend: backend, entries: map[string]*batchEntry{}, ctx: ctx, cancel: cancel}
}
func (b *batchService) close() {
	b.mu.Lock()
	b.cancel()
	b.mu.Unlock()
	b.wg.Wait()
}
func (b *batchService) purge(now time.Time) {
	for id, p := range b.entries {
		if (p.submitted.IsZero() || p.Done) && !now.Before(p.ExpiresAt) {
			delete(b.entries, id)
		}
	}
}
func (e *batchEntry) snapshot() batchView {
	v := e.batchView
	v.Items = append([]batchItem(nil), v.Items...)
	return v
}
func (b *batchService) preview(owner, op string, ids []string) (batchView, error) {
	if len(ids) < 1 || len(ids) > 32 {
		return batchView{}, errors.New("请选择 1–32 台主机")
	}
	if op != "start" && op != "restart" && op != "stop" {
		return batchView{}, errors.New("只允许批量启动、正常关机和重启")
	}
	now := time.Now().UTC()
	p := &batchEntry{owner: owner, batchView: batchView{ID: cloud.Token(16), Action: op, ExpiresAt: now.Add(3 * time.Minute)}}
	s := b.backend.State()
	byID := make(map[string]cloud.Instance, len(s.Instances))
	for _, v := range s.Instances {
		byID[v.ID] = v
	}
	for _, id := range ids {
		v, ok := byID[id]
		if !ok || id == "" {
			return batchView{}, errors.New("目标重复或已不存在，请刷新后重新选择")
		}
		delete(byID, id)
		item := batchItem{ID: v.ID, Name: v.Name, Status: "eligible"}
		if reason := cloud.BatchReason(v, op); reason != "" {
			item.Status = "skipped"
			item.Message = reason
		} else {
			p.remaining++
			switch op {
			case "start":
				item.Message = "启动虚拟机"
			case "stop":
				item.Message = "请求正常关机，连接将中断"
			case "restart":
				item.Message = "正常关机后启动，连接将中断"
			}
			if op != "stop" && v.Network == "nat" {
				item.Message += "，沿用现有 NAT 网络"
			}
		}
		p.Items = append(p.Items, item)
		p.before = append(p.before, v)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purge(now)
	if len(b.entries) >= 256 {
		return batchView{}, errors.New("当前批次过多，请稍后再试")
	}
	// Only the latest unsubmitted preview in one session is actionable.
	for id, e := range b.entries {
		if e.owner == owner && e.submitted.IsZero() {
			delete(b.entries, id)
		}
	}
	if p.remaining > 0 {
		b.entries[p.ID] = p
	}
	return p.snapshot(), nil
}
func (b *batchService) confirm(owner, id string) (batchView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now().UTC()
	b.purge(now)
	p := b.entries[id]
	if p == nil || p.owner != owner || !p.submitted.IsZero() || b.ctx.Err() != nil {
		return batchView{}, errors.New("预览已过期、替换或执行，请重新选择")
	}
	// A busy batch can't queue an unlimited backlog, even from a second tab.
	for _, other := range b.entries {
		if !other.submitted.IsZero() && !other.Done {
			return batchView{}, errors.New("已有批量操作在执行，请等待完成后重试")
		}
	}
	p.submitted = now
	p.ExpiresAt = now.Add(2 * time.Hour)
	queue := make(chan int, p.remaining)
	for i := range p.Items {
		if p.Items[i].Status != "eligible" {
			continue
		}
		p.Items[i].Status = "queued"
		p.Items[i].Message = "等待执行"
		queue <- i
	}
	close(queue)
	for n := 0; n < min(p.remaining, 2); n++ {
		b.wg.Add(1)
		go func() {
			defer b.wg.Done()
			for i := range queue {
				if b.ctx.Err() != nil {
					return
				}
				b.run(p, i)
			}
		}()
	}
	return p.snapshot(), nil
}
func (b *batchService) run(p *batchEntry, i int) {
	b.mu.Lock()
	item := &p.Items[i]
	item.Status = "running"
	item.Message = "等待虚拟机确认"
	v := p.before[i]
	b.mu.Unlock()
	completion, err := b.backend.StartBatchItem(v, p.Action)
	if err == nil {
		select {
		case e, ok := <-completion:
			err = e
			if !ok {
				err = errors.New("未收到执行结果，请检查主机状态")
			}
		case <-b.ctx.Done():
			return
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case errors.Is(err, cloud.ErrBatchChanged):
		item.Status = "skipped"
		item.Message = err.Error()
	case err != nil:
		item.Status = "failed"
		item.Message = err.Error()
	default:
		item.Status = "succeeded"
		switch p.Action {
		case "start":
			item.Message = "已启动"
		case "restart":
			item.Message = "已重新启动"
		case "stop":
			item.Message = "已正常关机"
		}
	}
	p.remaining--
	if p.remaining == 0 {
		p.Done = true
		p.ExpiresAt = time.Now().UTC().Add(2 * time.Hour)
		p.before = nil
	}
}
func (b *batchService) history(owner, id string) []batchView {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purge(time.Now())
	var found []*batchEntry
	for _, p := range b.entries {
		if p.owner == owner && !p.submitted.IsZero() && (id == "" || p.ID == id) {
			found = append(found, p)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].submitted.After(found[j].submitted) })
	list := make([]batchView, 0, len(found))
	for _, p := range found {
		list = append(list, p.snapshot())
	}
	return list
}
func (b *batchService) serve(w http.ResponseWriter, r *http.Request, owner string) {
	path := r.URL.Path
	var value batchView
	var err error
	switch {
	case r.Method == "GET" && path == "/api/batches":
		send(w, 200, map[string]any{"batches": b.history(owner, "")})
		return
	case r.Method == "GET" && strings.HasPrefix(path, "/api/batches/"):
		id := strings.TrimPrefix(path, "/api/batches/")
		if id != "" {
			if list := b.history(owner, id); len(list) == 1 {
				send(w, 200, list[0])
				return
			}
		}
		fail(w, 404, "找不到批次或已过期")
		return
	case r.Method == "POST" && path == "/api/batches/preview":
		var d struct {
			Action string   `json:"action"`
			IDs    []string `json:"ids"`
		}
		if body(r, &d) != nil {
			fail(w, 400, "批量操作格式无效")
			return
		}
		value, err = b.preview(owner, d.Action, d.IDs)
	case r.Method == "POST" && path == "/api/batches/confirm":
		var d struct {
			ID string `json:"id"`
		}
		if body(r, &d) != nil || d.ID == "" {
			fail(w, 400, "请提交有效的预览编号")
			return
		}
		value, err = b.confirm(owner, d.ID)
	default:
		fail(w, 404, "未找到批量操作")
		return
	}
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	if path == "/api/batches/confirm" {
		send(w, 202, value)
		return
	}
	send(w, 200, value)
}
