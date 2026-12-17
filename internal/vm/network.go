package vm

import (
	"errors"
	"fmt"
	"strings"
)

// Port forwards TCP on IPv4 loopback to one guest TCP port. The listening
// address and protocol are fixed, never interpolated from user input.
type Port struct {
	Host  int `json:"host"`
	Guest int `json:"guest"`
}

func (s Spec) checkNetwork() error {
	switch s.Network {
	case "", "isolated", "nat":
	default:
		return errors.New("网络模式必须是 isolated 或 nat")
	}
	if s.SSHPort < 1024 || s.SSHPort > 65535 {
		return errors.New("无效的 SSH 映射端口")
	}
	if len(s.Ports) > 4 {
		return errors.New("每台云主机最多增加 4 条端口转发")
	}
	used := map[int]bool{s.SSHPort: true}
	for _, p := range s.Ports {
		if p.Host < 1024 || p.Host > 65535 || p.Guest < 1 || p.Guest > 65535 {
			return errors.New("宿主端口须为 1024–65535，客户机端口须为 1–65535")
		}
		if used[p.Host] {
			return fmt.Errorf("宿主端口 %d 重复", p.Host)
		}
		used[p.Host] = true
	}
	return nil
}

// Call only after checkNetwork. Unknown modes are never treated as opt-in.
func (s Spec) netdev() string {
	var net strings.Builder
	net.WriteString("user,id=net0,restrict=")
	if s.Network == "nat" {
		net.WriteString("off")
	} else {
		net.WriteString("on")
	}
	for _, p := range append([]Port{{Host: s.SSHPort, Guest: 22}}, s.Ports...) {
		fmt.Fprintf(&net, ",hostfwd=tcp:127.0.0.1:%d-:%d", p.Host, p.Guest)
	}
	return net.String()
}
