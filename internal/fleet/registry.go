// Package fleet owns enrollment, stable peer identity and short-lived consoles.
// It has no dependency on QEMU or the local guest store.
package fleet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const Protocol = 1
const maxHosts = 32

var (
	ErrUnknown  = errors.New("宿主机不存在或已移除")
	ErrIdentity = errors.New("远端身份或协议版本不匹配，连接已停止。请核对宿主机后重新登记")
	validID     = regexp.MustCompile("^[a-f0-9]{32}$")
	validVM     = regexp.MustCompile("^v-[a-f0-9]{12}$")
	validLabel  = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,47}$`)
	validUser   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$`)
	validPart   = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

type Target struct {
	Label   string `json:"label"`
	Address string `json:"address"`
	User    string `json:"user"`
	Port    int    `json:"port"`
}
type Guest struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int    `json:"memoryMiB"`
	DiskGiB   int    `json:"diskGiB"`
	Network   string `json:"network"`
	Desktop   bool   `json:"desktop"`
}
type BaseImage struct {
	ID           string `json:"id"`
	SHA256       string `json:"sha256"`
	Status       string `json:"status"`
	MinDiskGiB   int    `json:"minDiskGiB"`
	MinMemoryMiB int    `json:"minMemoryMiB"`
}
type Inventory struct {
	Dispatch    int         `json:"dispatch,omitempty"`
	Unavailable bool        `json:"unavailable,omitempty"`
	Images      []BaseImage `json:"images,omitempty"`
	Version     string      `json:"version"`
	Arch        string      `json:"arch"`
	OS          string      `json:"os"`
	Accelerator string      `json:"accelerator"`
	CPUs        int         `json:"cpus"`
	MemoryMiB   int         `json:"memoryMiB"`
	FreeDiskGiB int         `json:"freeDiskGiB"`
	Instances   []Guest     `json:"instances"`
}
type Host struct {
	Target
	Inventory
	ID        string     `json:"id"`
	Online    bool       `json:"online"`
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// NodeReply is only exchanged over the authenticated SSH channel. Never
// persist it or expose its node identity, port or ticket in the host list.
type NodeReply struct {
	Protocol  int       `json:"protocol"`
	NodeID    string    `json:"nodeId"`
	Inventory Inventory `json:"inventory"`
	Port      int       `json:"port,omitempty"`
	Ticket    string    `json:"ticket,omitempty"`
}
type Connector interface {
	Inspect(context.Context, Target, bool) (NodeReply, error)
	Dial(context.Context, Target, int) (net.Conn, error)
}
type record struct {
	Target
	ID     string `json:"id"`
	NodeID string `json:"nodeId"`
}
type Registry struct {
	mu        sync.Mutex
	dir, self string
	transport Connector
	hosts     map[string]record
	cache     map[string]Host
	gates     map[string]*gateway
	closed    bool
	limit     chan struct{}
	transfers map[string]context.CancelFunc
}

func token() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (t Target) valid() bool {
	if !validLabel.MatchString(t.Label) || !validUser.MatchString(t.User) || strings.EqualFold(t.User, "root") || t.Port < 1 || t.Port > 65535 || len(t.Address) > 253 {
		return false
	}
	if ip := net.ParseIP(t.Address); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast()
	}
	for _, part := range strings.Split(t.Address, ".") {
		if !validPart.MatchString(part) {
			return false
		}
	}
	return true
}
func readPrivate(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Size() > 65536 {
		return nil, errors.New("宿主机登记文件不安全，已停止读取")
	}
	return os.ReadFile(path)
}
func NodeID(dir string) (string, error) {
	data, e := readPrivate(filepath.Join(dir, "node.id"))
	if e != nil {
		return "", e
	}
	id := strings.TrimSpace(string(data))
	if !validID.MatchString(id) {
		return "", ErrIdentity
	}
	return id, nil
}
func New(dir string, c Connector) (*Registry, error) {
	id, err := NodeID(dir)
	if os.IsNotExist(err) {
		// Called once under the control plane's exclusive data-directory lock.
		id = token()
		err = writeFile(dir, "node.id", []byte(id+"\n"))
	}
	if err != nil {
		return nil, err
	}
	r := &Registry{dir: dir, self: id, transport: c, hosts: map[string]record{}, cache: map[string]Host{}, gates: map[string]*gateway{}, limit: make(chan struct{}, 4), transfers: map[string]context.CancelFunc{}}
	data, e := readPrivate(filepath.Join(dir, "hosts.json"))
	if os.IsNotExist(e) {
		return r, nil
	}
	if e != nil {
		return nil, e
	}
	var records []record
	if json.Unmarshal(data, &records) != nil || records == nil || len(records) > maxHosts {
		return nil, errors.New("宿主机列表损坏，未覆盖原文件")
	}
	for _, h := range records {
		if !h.Target.valid() || !validID.MatchString(h.ID) || !validID.MatchString(h.NodeID) || r.conflicts(h) {
			return nil, ErrIdentity
		}
		r.hosts[h.ID] = h
	}
	return r, nil
}
func writeFile(dir, name string, data []byte) error {
	tmp, e := os.CreateTemp(dir, ".hosts-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.Write(data); e == nil {
		e = tmp.Sync()
	}
	if ce := tmp.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}
func (r *Registry) conflicts(h record) bool {
	if h.NodeID == r.self {
		return true
	}
	for _, other := range r.hosts {
		if h.ID == other.ID || h.NodeID == other.NodeID || strings.EqualFold(h.Label, other.Label) ||
			strings.EqualFold(h.Address, other.Address) && h.User == other.User && h.Port == other.Port {
			return true
		}
	}
	return false
}
func (r *Registry) save(next *record, drop string) error {
	all := make([]record, 0, len(r.hosts)+1)
	for id, h := range r.hosts {
		if id != drop {
			all = append(all, h)
		}
	}
	if next != nil {
		all = append(all, *next)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return writeFile(r.dir, "hosts.json", b)
}
func (r *Registry) List() []Host {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]Host, 0, len(r.hosts))
	for id, h := range r.hosts {
		x, ok := r.cache[id]
		if !ok {
			x = Host{ID: id, Target: h.Target, Inventory: Inventory{Instances: []Guest{}}}
		}
		all = append(all, x)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Label < all[j].Label })
	return all
}
func validateReply(n NodeReply, open bool) error {
	if n.Protocol != Protocol || !validID.MatchString(n.NodeID) || len(n.Inventory.Instances) > 2048 || n.Inventory.Version == "" {
		return ErrIdentity
	}
	if open {
		b, err := hex.DecodeString(n.Ticket)
		if err != nil || len(b) != 32 || n.Port < 1024 || n.Port > 65535 {
			return ErrIdentity
		}
	} else if n.Port != 0 || n.Ticket != "" {
		return ErrIdentity
	}
	seen := map[string]bool{}
	for _, v := range n.Inventory.Instances {
		if !validVM.MatchString(v.ID) || seen[v.ID] || !validLabel.MatchString(v.Name) {
			return ErrIdentity
		}
		seen[v.ID] = true
	}
	return nil
}
func (r *Registry) inspect(ctx context.Context, t Target, open bool) (NodeReply, error) {
	select {
	case r.limit <- struct{}{}:
		defer func() { <-r.limit }()
	default:
		return NodeReply{}, errors.New("正在连接其他宿主机，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	n, e := r.transport.Inspect(ctx, t, open)
	if e != nil {
		return NodeReply{}, e
	}
	if e = validateReply(n, open); e != nil {
		return NodeReply{}, e
	}
	if n.Inventory.Instances == nil {
		n.Inventory.Instances = []Guest{}
	}
	return n, nil
}
func (r *Registry) remember(h record, n NodeReply, e error) Host {
	now := time.Now().UTC()
	x := Host{Target: h.Target, ID: h.ID, Inventory: n.Inventory, Online: e == nil, CheckedAt: &now}
	if e != nil {
		x.Error = e.Error()
		x.Inventory = Inventory{Instances: []Guest{}}
	}
	r.cache[h.ID] = x
	return x
}
func (r *Registry) Add(ctx context.Context, t Target) (Host, error) {
	t.Label = strings.TrimSpace(t.Label)
	t.User = strings.TrimSpace(t.User)
	t.Address = strings.TrimSpace(t.Address)
	if t.Port == 0 {
		t.Port = 22
	}
	if !t.valid() {
		return Host{}, errors.New("请检查名称、地址、普通 SSH 用户名和端口")
	}
	n, err := r.inspect(ctx, t, false)
	if err != nil {
		return Host{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := record{Target: t, ID: token(), NodeID: n.NodeID}
	if r.closed || len(r.hosts) >= maxHosts {
		return Host{}, fmt.Errorf("服务已停止或已登记 %d 台宿主机", maxHosts)
	}
	if r.conflicts(h) {
		return Host{}, errors.New("重复的名称、地址或主机身份，不能添加本机或同一宿主机的别名")
	}
	if e := r.save(&h, ""); e != nil {
		return Host{}, errors.New("无法保存宿主机登记信息")
	}
	r.hosts[h.ID] = h
	return r.remember(h, n, nil), nil
}
func (r *Registry) probe(ctx context.Context, id string, open bool) (Host, NodeReply, error) {
	r.mu.Lock()
	h, ok := r.hosts[id]
	r.mu.Unlock()
	if !ok {
		return Host{}, NodeReply{}, ErrUnknown
	}
	n, e := r.inspect(ctx, h.Target, open)
	if e == nil && n.NodeID != h.NodeID {
		e = ErrIdentity
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.hosts[id] != h {
		return Host{}, NodeReply{}, ErrUnknown
	}
	if e != nil {
		if errors.Is(e, ErrIdentity) && r.transfers[id] != nil {
			r.transfers[id]()
		}
		r.closeGate(id)
		n = NodeReply{}
	}
	return r.remember(h, n, e), n, e
}
func (r *Registry) Refresh(ctx context.Context, id string) (Host, error) {
	h, _, e := r.probe(ctx, id, false)
	if h.ID != "" {
		return h, nil
	}
	return h, e
}
func (r *Registry) Remove(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.hosts[id]; !ok || r.closed {
		return ErrUnknown
	}
	if e := r.save(nil, id); e != nil {
		return errors.New("无法更新本机宿主机列表")
	}
	if stop := r.transfers[id]; stop != nil {
		stop()
	}
	delete(r.hosts, id)
	delete(r.cache, id)
	r.closeGate(id)
	return nil
}
func (r *Registry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for _, stop := range r.transfers {
		stop()
	}
	for id := range r.gates {
		r.closeGate(id)
	}
}
