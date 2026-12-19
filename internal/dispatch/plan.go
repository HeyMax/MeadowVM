// Package dispatch ranks independent hosts. Every mutation needs an explicit,
// single-use selection. It never silently falls back to a different machine.
package dispatch

import (
	"errors"
	"sort"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
	"meadowvm/internal/images"
)

type Task struct {
	Kind       string         `json:"kind"`
	HostID     string         `json:"hostId,omitempty"`
	ImageID    string         `json:"imageId,omitempty"`
	InstanceID string         `json:"instanceId,omitempty"`
	Request    *cloud.Request `json:"request,omitempty"`
}
type Candidate struct {
	HostID       string `json:"hostId"`
	Label        string `json:"label"`
	Eligible     bool   `json:"eligible"`
	Reason       string `json:"reason"`
	Cached       bool   `json:"cached"`
	AvailableMiB int    `json:"availableMiB"`
	FreeDiskGiB  int    `json:"freeDiskGiB"`
	Arch         string `json:"arch"`
	accelerated  bool
	digest       string
}
type Plan struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`
	ExpiresAt   time.Time   `json:"expiresAt"`
	Candidates  []Candidate `json:"candidates"`
	Recommended string      `json:"recommended"`
	task        Task
	source      cloud.Instance
	owner       string
}

func Inventory(s cloud.State) fleet.Inventory {
	h := s.Host
	inv := fleet.Inventory{Dispatch: fleet.DeliveryProtocol, Unavailable: h.Problem != "", Version: h.Version, Arch: h.Arch, OS: h.OS, Accelerator: h.Accelerator, CPUs: h.CPUs, MemoryMiB: h.MemoryMiB, FreeDiskGiB: h.FreeDiskGiB, Instances: []fleet.Guest{}}
	for _, v := range s.Instances {
		inv.Instances = append(inv.Instances, fleet.Guest{ID: v.ID, Name: v.Name, Status: v.Status, CPUs: v.CPUs, MemoryMiB: v.MemoryMiB, DiskGiB: v.DiskGiB, Network: v.Network, Desktop: v.Desktop})
	}
	for _, im := range s.Images {
		if im.Deprecated {
			continue
		}
		for _, pin := range images.Catalog() {
			if im.ID == pin.ID {
				inv.Images = append(inv.Images, fleet.BaseImage{ID: im.ID, SHA256: pin.SHA256, Status: im.Status, MinMemoryMiB: im.MinMemoryMiB, MinDiskGiB: im.MinDiskGiB})
			}
		}
	}
	return inv
}
func local(s cloud.State) fleet.Host {
	return fleet.Host{ID: "local", Target: fleet.Target{Label: "本机"}, Online: true, Inventory: Inventory(s)}
}
func findImage(h fleet.Host, id string) fleet.BaseImage {
	for _, im := range h.Images {
		if im.ID == id {
			return im
		}
	}
	return fleet.BaseImage{}
}
func (p Plan) image() string {
	switch p.Kind {
	case "create":
		return p.task.Request.ImageID
	case "migrate":
		return p.source.ImageID
	}
	return p.task.ImageID
}
func (p Plan) assess(src, h fleet.Host) Candidate {
	c := Candidate{HostID: h.ID, Label: h.Label, Arch: h.Arch, FreeDiskGiB: h.FreeDiskGiB, AvailableMiB: h.MemoryMiB * 3 / 4, accelerated: h.Accelerator == "kvm" || h.Accelerator == "hvf"}
	reject := func(reason string) Candidate { c.Reason = reason; return c }
	if !h.Online {
		return reject("连接失败，请检查 SSH 和远端服务")
	}
	if h.Dispatch != fleet.DeliveryProtocol {
		return reject("需升级目标宿主机至支持调度的版本")
	}
	if h.Unavailable && p.Kind != "image" {
		return reject("目标虚拟化环境未就绪")
	}
	im := findImage(h, p.image())
	sourceImage := findImage(src, p.image())
	if im.ID == "" || len(im.SHA256) != 64 {
		return reject("目标镜像目录不含该版本")
	}
	c.digest = im.SHA256
	c.Cached = im.Status == "ready"
	if p.Kind != "create" && (src.Arch != h.Arch || sourceImage.SHA256 != im.SHA256) {
		return reject("架构或镜像校验值不匹配")
	}
	cpus := h.CPUs * 2
	name := p.source.Name
	if p.Kind == "create" {
		name = p.task.Request.Name
	}
	for _, v := range h.Instances {
		if p.Kind != "image" && (v.Name == name || v.ID == p.task.InstanceID) {
			return reject("目标已有同名或同一身份的虚拟机")
		}
		if v.Status != "stopped" {
			cpus -= v.CPUs
			c.AvailableMiB -= v.MemoryMiB
		}
	}
	c.AvailableMiB = max(c.AvailableMiB, 0)
	if h.FreeDiskGiB < 2 && !(p.Kind == "image" && c.Cached) {
		return reject("目标可用空间不足 2 GiB")
	}
	if p.Kind != "migrate" && !c.Cached && im.Status != "missing" {
		return reject("目标镜像忙或异常，请先检查镜像库")
	}
	switch p.Kind {
	case "create":
		q := p.task.Request
		if q.MemoryMiB < im.MinMemoryMiB || q.DiskGiB < im.MinDiskGiB {
			return reject("低于目标镜像最低配置")
		}
		if cpus < q.CPUs || c.AvailableMiB < q.MemoryMiB {
			return reject("可分配的 CPU 或内存不足")
		}
		c.Reason = "将在目标下载官方镜像并启动"
		if c.Cached {
			c.Reason = "可直接使用目标缓存"
		}
	case "image":
		if c.Cached {
			c.Reason = "已缓存，复核后跳过传输"
		} else {
			c.Reason = "向目标发送并校验镜像"
		}
	case "migrate":
		c.Reason = "独立系统盘，迁入后关机并隔离"
	}
	c.Eligible = true
	return c
}
func (p *Plan) rank() {
	sort.SliceStable(p.Candidates, func(i, j int) bool {
		a, b := p.Candidates[i], p.Candidates[j]
		if a.Eligible != b.Eligible {
			return a.Eligible
		}
		if a.accelerated != b.accelerated {
			return a.accelerated
		}
		if a.Cached != b.Cached {
			return a.Cached
		}
		if a.AvailableMiB != b.AvailableMiB {
			return a.AvailableMiB > b.AvailableMiB
		}
		if a.FreeDiskGiB != b.FreeDiskGiB {
			return a.FreeDiskGiB > b.FreeDiskGiB
		}
		return a.HostID == "local" && b.HostID != "local"
	})
	if len(p.Candidates) > 0 && p.Candidates[0].Eligible {
		p.Recommended = p.Candidates[0].HostID
	}
}

var invalid = errors.New("请检查任务类型、目标和配置")

func (p *Plan) validate(m *cloud.Manager, src fleet.Host) error {
	t := p.task
	switch t.Kind {
	case "create":
		if t.HostID != "" || t.InstanceID != "" || t.ImageID != "" || t.Request == nil || t.Request.UseNetKVM || t.Request.Workstation || findImage(src, t.Request.ImageID).ID == "" {
			return invalid
		}
		network, e := cloud.CreationNetwork(t.Request.InitialNetwork)
		if e != nil {
			return e
		}
		t.Request.InitialNetwork = network
		return m.ValidatePlacement(*t.Request)
	case "image":
		if t.HostID == "" || t.HostID == "local" || t.InstanceID != "" || t.Request != nil || findImage(src, t.ImageID).Status != "ready" {
			return errors.New("请指定本机已校验的目录镜像和目标宿主机")
		}
	case "migrate":
		if t.HostID == "" || t.HostID == "local" || t.InstanceID == "" || t.ImageID != "" || t.Request != nil {
			return invalid
		}
		v, err := m.CheckExport(t.InstanceID)
		if err != nil {
			return err
		}
		p.source = v
	default:
		return invalid
	}
	return nil
}
