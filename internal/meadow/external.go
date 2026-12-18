package meadow

import (
	"errors"
	"meadowvm/internal/cloud"
	"time"
)

// ExternalRequest is deliberately narrower than a prompt or a VM command.
// It never accepts paths, port mappings, scripts or an approval decision.
type ExternalRequest struct {
	Network     string `json:"network,omitempty"`
	Action      string `json:"action"`
	InstanceID  string `json:"instanceId,omitempty"`
	ImageID     string `json:"imageId,omitempty"`
	Workstation bool   `json:"workstation,omitempty"`
	Name        string `json:"name,omitempty"`
	CPUs        int    `json:"cpus,omitempty"`
	Memory      int    `json:"memoryMiB,omitempty"`
	Disk        int    `json:"diskGiB,omitempty"`
}

func (a *Assistant) Propose(owner string, x ExternalRequest) (Reply, error) {
	s := a.backend.State()
	i := Intent{Action: x.Action, CPUs: x.CPUs, Memory: x.Memory, Disk: x.Disk, Target: x.InstanceID}
	invalid := errors.New("请按操作类型提供准确的镜像、实例和规格参数")
	var prior *Intent
	if (x.Action != "create" && x.Network != "") || x.CPUs < 0 || x.Disk < 0 || x.Memory < 0 {
		return Reply{}, invalid
	}
	switch x.Action {
	case "create":
		if x.InstanceID != "" || x.ImageID == "" || !validName.MatchString(x.Name) {
			return Reply{}, invalid
		}
		i.Name = x.Name
		i.network = x.Network
		for _, img := range s.Images {
			if img.ID == x.ImageID && !img.Deprecated {
				i.System = img.Family
				if x.Workstation {
					if i.System != "alpine" {
						return Reply{}, invalid
					}
					i.System = "workstation"
				}
				i.image = x.ImageID
				prior = &i
				break
			}
		}
		if prior == nil && !x.Workstation {
			for _, media := range s.Media {
				if media.ID == x.ImageID && media.Windows && media.Arch == s.Host.Arch {
					i.System = "windows"
					// Pin the chosen ISO even when the host has more than one.
					chosen := []cloud.Media{media}
					for _, other := range s.Media {
						if other.ID == cloud.NetKVMID && !other.Windows {
							chosen = append(chosen, other)
						}
					}
					s.Media = chosen
					prior = &i
					break
				}
			}
		}
		if prior == nil {
			return Reply{}, errors.New("请用目录中的 Linux 镜像或已导入的 Windows 安装盘。macOS 在原生面板管理")
		}
	case "start", "stop", "restart", "snapshot", "backup", "resize":
		v, ok := byID(s, x.InstanceID)
		if !ok || x.ImageID != "" || x.Workstation || x.Disk != 0 {
			return Reply{}, invalid
		}
		if v.ISO && (x.Action == "snapshot" || x.Action == "backup" || x.Action == "resize") {
			return Reply{}, errors.New("不通过 Agent 修改安装盘实例的规格或保存它的系统盘")
		}
		if x.Action == "resize" {
			if x.Name != "" || (x.CPUs == 0 && x.Memory == 0) {
				return Reply{}, invalid
			}
			for _, img := range s.Images {
				if img.ID == v.ImageID && x.Memory != 0 && x.Memory < img.MinMemoryMiB {
					return Reply{}, invalid
				}
			}
		} else if x.CPUs != 0 || x.Memory != 0 {
			return Reply{}, invalid
		}
		if x.Action == "snapshot" || x.Action == "backup" {
			i.Label = x.Name
		} else if x.Name != "" {
			return Reply{}, invalid
		}
	default:
		return Reply{}, invalid
	}
	r, p, _, _ := planFor(s, "", i, x.InstanceID, prior, true)
	if p == nil {
		return Reply{}, errors.New(r.Text)
	}
	if x.Action == "create" && p.request.ImageID != x.ImageID {
		return Reply{}, invalid
	}
	if p.before.ISO && p.before.MediaAttached {
		p.preview.Details = append(p.preview.Details, "当前仍挂有安装盘，请确认系统安装没有进行中。")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expire()
	if len(a.conversations) >= 256 {
		return Reply{}, errors.New("请稍后重试")
	}
	id := cloud.Token(16)
	a.conversations[id] = &thread{owner: owner, id: id, pending: p, active: time.Now()}
	r.Conversation = id
	return r, nil
}
