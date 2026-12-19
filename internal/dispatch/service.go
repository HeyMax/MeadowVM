package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
)

type Job struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	HostID     string    `json:"hostId"`
	Label      string    `json:"label"`
	Status     string    `json:"status"`
	Message    string    `json:"message"`
	InstanceID string    `json:"instanceId,omitempty"`
	Bytes      int64     `json:"bytes"`
	StartedAt  time.Time `json:"startedAt"`
	owner      string
	finished   time.Time
}
type Service struct {
	cloud  *cloud.Manager
	peers  *fleet.Registry
	mu     sync.Mutex
	plans  map[string]Plan
	jobs   map[string]*Job
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(m *cloud.Manager, peers *fleet.Registry) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{cloud: m, peers: peers, plans: map[string]Plan{}, jobs: map[string]*Job{}, ctx: ctx, cancel: cancel}
}
func (s *Service) Close() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}
func (s *Service) purge() {
	now := time.Now()
	for id, p := range s.plans {
		if !now.Before(p.ExpiresAt) {
			delete(s.plans, id)
		}
	}
	for id, j := range s.jobs {
		if !j.finished.IsZero() && now.Sub(j.finished) > 2*time.Hour {
			delete(s.jobs, id)
		}
	}
}
func (s *Service) Jobs(owner string) []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purge()
	out := []Job{}
	for _, j := range s.jobs {
		if j.owner == owner {
			out = append(out, *j)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

func (s *Service) Preview(ctx context.Context, owner string, t Task) (Plan, error) {
	ctx, cancel := context.WithTimeout(ctx, 36*time.Second)
	defer cancel()
	if t.Request != nil {
		// Own the plan's immutable request even when called by a non-HTTP adapter.
		q := *t.Request
		t.Request = &q
	}
	src := local(s.cloud.State())
	p := Plan{ID: cloud.Token(16), Kind: t.Kind, owner: owner, task: t}
	if err := p.validate(s.cloud, src); err != nil {
		return Plan{}, err
	}
	if t.Kind == "create" {
		p.Candidates = append(p.Candidates, p.assess(src, src))
	}
	// Refresh only on an explicit preview. Never use a previous online badge
	// for a placement decision, or probe other hosts for a targeted transfer.
	var wg sync.WaitGroup
	limit := make(chan struct{}, 4)
	for _, h := range s.peers.List() {
		if t.HostID != "" && h.ID != t.HostID {
			continue
		}
		p.Candidates = append(p.Candidates, Candidate{HostID: h.ID, Label: h.Label})
	}
	for i := range p.Candidates {
		if p.Candidates[i].HostID == "local" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := p.Candidates[i]
			select {
			case limit <- struct{}{}:
				defer func() { <-limit }()
			case <-ctx.Done():
				c.Reason = "连接超时"
				p.Candidates[i] = c
				return
			}
			h, e := s.peers.Refresh(ctx, c.HostID)
			if e != nil {
				c.Reason = "连接失败，请刷新后重试"
				p.Candidates[i] = c
				return
			}
			p.Candidates[i] = p.assess(src, h)
		}()
	}
	wg.Wait()
	if len(p.Candidates) == 0 {
		return Plan{}, fleet.ErrUnknown
	}
	p.rank()
	p.ExpiresAt = time.Now().UTC().Add(3 * time.Minute)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purge()
	if s.ctx.Err() != nil {
		return Plan{}, s.ctx.Err()
	}
	if len(s.plans) >= 128 {
		return Plan{}, errors.New("预览过多，请稍后再试")
	}
	for id, old := range s.plans {
		if old.owner == owner {
			delete(s.plans, id)
		}
	}
	saved := p
	saved.Candidates = append([]Candidate(nil), p.Candidates...)
	s.plans[p.ID] = saved
	return p, nil
}

func (s *Service) Confirm(owner, id, hostID string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purge()
	p, ok := s.plans[id]
	if !ok || p.owner != owner || s.ctx.Err() != nil {
		return Job{}, errors.New("预览已过期或已经提交，请重新预览")
	}
	var selected Candidate
	for _, c := range p.Candidates {
		if c.HostID == hostID {
			selected = c
			break
		}
	}
	if !selected.Eligible {
		return Job{}, errors.New("目标未被本次预览允许")
	}
	running := 0
	for _, j := range s.jobs {
		if j.Status == "running" {
			if j.HostID == hostID {
				return Job{}, errors.New("目标正在处理另一项任务")
			}
			running++
		}
	}
	if running >= 4 {
		return Job{}, errors.New("已有四项任务正在执行，请稍后重试")
	}
	if len(s.jobs) >= 128 {
		var oldest *Job
		for _, j := range s.jobs {
			if !j.finished.IsZero() && (oldest == nil || j.finished.Before(oldest.finished)) {
				oldest = j
			}
		}
		if oldest != nil {
			delete(s.jobs, oldest.ID)
		}
	}
	delete(s.plans, id)
	j := &Job{ID: cloud.Token(16), Kind: p.Kind, HostID: hostID, Label: selected.Label, Status: "running", Message: "正在复核目标宿主机", StartedAt: time.Now().UTC(), owner: owner}
	s.jobs[j.ID] = j
	s.wg.Add(1)
	go s.run(p, selected, j)
	return *j, nil
}

type counter struct {
	dst      io.Writer
	progress func(int64)
	n        int64
	last     time.Time
}

func (w *counter) Write(b []byte) (int, error) {
	n, e := w.dst.Write(b)
	w.n += int64(n)
	if time.Since(w.last) >= 250*time.Millisecond {
		w.progress(w.n)
		w.last = time.Now()
	}
	return n, e
}

func (s *Service) run(p Plan, c Candidate, j *Job) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Hour)
	defer cancel()
	ack, err := s.execute(ctx, p, c, j)
	s.mu.Lock()
	defer s.mu.Unlock()
	j.finished = time.Now()
	j.Status = "failed"
	j.InstanceID = ack.InstanceID
	if err != nil {
		j.Message = err.Error()
		return
	}
	switch {
	case p.Kind == "create" && ack.Result == "created" && ack.InstanceID != "":
		j.Message = "已创建并启动，SSH 就绪情况见目标详情"
	case p.Kind == "image" && ack.Result == "synced":
		j.Message = "镜像已传输并通过目标端 SHA-256 校验"
	case p.Kind == "image" && ack.Result == "reused":
		j.Message = "目标已有相同镜像，复核通过，已跳过传输"
	case p.Kind == "migrate" && ack.Result == "migrated" && ack.InstanceID == p.source.ID:
		j.Message = "迁入完成，目标已关机并隔离。请勿同时启动源机和目标机"
	case ack.Result == "start-failed":
		j.Message = "目标已登记，但启动失败，请到目标控制台查看详情"
		return
	default:
		j.Message = "目标未确认完成，请检查目标清单与剩余空间"
		return
	}
	j.Status = "succeeded"
}

func (s *Service) execute(ctx context.Context, p Plan, c Candidate, j *Job) (fleet.Receipt, error) {
	var empty fleet.Receipt
	src := local(s.cloud.State())
	old := p.source
	if err := p.validate(s.cloud, src); err != nil {
		return empty, err
	}
	if p.Kind == "migrate" && (old.Request != p.source.Request || !old.CreatedAt.Equal(p.source.CreatedAt) || old.Network != p.source.Network || old.SSHPort != p.source.SSHPort) {
		return empty, errors.New("源云主机已变化，请重新预览")
	}
	h := src
	if c.HostID != "local" {
		var err error
		h, err = s.peers.Refresh(ctx, c.HostID)
		if err != nil {
			return empty, err
		}
	}
	fresh := p.assess(src, h)
	if !fresh.Eligible {
		return empty, errors.New(fresh.Reason)
	}
	if fresh.digest != c.digest || fresh.Arch != c.Arch || fresh.Cached != c.Cached {
		return empty, errors.New("目标架构或缓存已变化，请重新预览")
	}
	s.mu.Lock()
	switch p.Kind {
	case "image":
		j.Message = "正在校验镜像"
	case "migrate":
		j.Message = "正在准备独立系统盘并传输"
	case "create":
		j.Message = "正在创建并等待虚拟机启动"
	}
	s.mu.Unlock()
	if h.ID == "local" {
		return waitForStart(ctx, s.cloud, *p.task.Request)
	}
	return s.peers.Deliver(ctx, h.ID, func(ctx context.Context, w io.Writer) error {
		if err := json.NewEncoder(w).Encode(header{Task: p.task, Arch: h.Arch, SHA256: c.digest, Reuse: c.Cached && p.Kind == "image"}); err != nil {
			return errors.New("目标连接已中断")
		}
		progress := func(n int64) { s.mu.Lock(); j.Bytes = n; s.mu.Unlock() }
		out := &counter{dst: w, progress: progress}
		defer func() { progress(out.n) }()
		switch p.Kind {
		case "image":
			if !c.Cached {
				if err := s.cloud.ShareImage(ctx, p.task.ImageID, out); err != nil {
					return errors.New("发送失败，请检查源镜像、SSH 和目标空间")
				}
			}
		case "migrate":
			if err := s.cloud.ExportExpectedGuest(ctx, old, out); err != nil {
				return errors.New("系统盘导出或传输失败，请核对源机状态、可用空间及 SSH 连接")
			}
		}
		return nil
	})
}
