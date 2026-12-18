package cloud

import (
	"errors"
	"fmt"
	"meadowvm/internal/vm"
	"net"
	"strconv"
)

type Config struct {
	WindowsNIC    *string   `json:"windowsNIC,omitempty"`
	DriverImageID *string   `json:"driverImageId,omitempty"`
	CPUs          int       `json:"cpus"`
	MemoryMiB     int       `json:"memoryMiB"`
	Network       string    `json:"network"`
	Ports         []vm.Port `json:"ports"`
}

func (m *Manager) inUse(port int, except string) bool {
	for _, v := range m.items {
		if v.SSHPort == port {
			return true
		}
		if v.ID != except {
			for _, p := range v.Ports {
				if p.Host == port {
					return true
				}
			}
		}
	}
	return false
}
func (m *Manager) Configure(id string, c Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if v.Status != "stopped" && v.Status != "error" {
		return errors.New("请先关机再调整配置")
	}
	live, e := vm.State(m.spec(*v))
	if e != nil {
		return e
	}
	if live {
		return errors.New("请先关机再调整配置")
	}
	next := *v
	if c.WindowsNIC != nil {
		next.WindowsNIC = *c.WindowsNIC
	}
	if c.DriverImageID != nil {
		next.DriverImageID = *c.DriverImageID
	}
	if err := m.validateDevices(next); err != nil {
		return err
	}
	next.CPUs = c.CPUs
	next.MemoryMiB = c.MemoryMiB
	if v.Windows && (c.MemoryMiB < 4096 || c.CPUs < 2) {
		return errors.New("Windows 11 至少需要 2 核和 4096 MiB 内存")
	}
	if err := m.validate(next.Request); err != nil {
		return err
	}
	if c.Network != "isolated" && c.Network != "nat" {
		return errors.New("必须明确选择网络模式")
	}
	if len(c.Ports) > 4 {
		return errors.New("最多设置 4 条转发")
	}
	used := map[int]bool{}
	for _, p := range c.Ports {
		if p.Host < 1024 || p.Host > 65535 || p.Guest < 1 || p.Guest > 65535 {
			return errors.New("转发端口号无效")
		}
		if used[p.Host] || m.inUse(p.Host, id) {
			return fmt.Errorf("主机端口 %d 已分配", p.Host)
		}
		addr := "127.0.0.1:" + strconv.Itoa(p.Host)
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			return fmt.Errorf("主机端口 %d 不可用", p.Host)
		}
		l.Close()
		used[p.Host] = true
	}
	next.Network = c.Network
	next.Ports = append([]vm.Port{}, c.Ports...)
	if err := m.save(&next); err != nil {
		return err
	}
	*v = next
	m.audit("configure-"+v.Network, id, "ok")
	return nil
}

// Caller holds the manager lock or is loading the private state before serving.
func validateDeviceIDs(v Instance) error {
	if !v.Windows && (v.WindowsNIC != "" || v.DriverImageID != "") {
		return errors.New("仅 Windows 安装盘实例支持此设备设置")
	}
	if v.WindowsNIC != "" && v.WindowsNIC != "e1000e" && v.WindowsNIC != "virtio" {
		return errors.New("不支持该网卡型号")
	}
	if v.DriverImageID != "" {
		if !v.ISO || !mediaID.MatchString(v.DriverImageID) || v.DriverImageID == v.ImageID {
			return errors.New("请在镜像库中选择已导入的独立驱动 ISO")
		}
	}
	return nil
}

func (m *Manager) validateDevices(v Instance) error {
	if e := validateDeviceIDs(v); e != nil {
		return e
	}
	if v.DriverImageID != "" {
		if im, ok := m.media[v.DriverImageID]; !ok || im.Windows {
			return errors.New("请选择已导入、未标记为 Windows 系统的驱动 ISO")
		}
	}
	return nil
}
