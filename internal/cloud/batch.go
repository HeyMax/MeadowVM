package cloud

import (
	"errors"
	"reflect"
)

var ErrBatchChanged = errors.New("预览后主机状态或配置已改变，请重新选择")

// BatchReason is shared between preview and execution. In particular, an
// attached installer must never receive keystrokes or a power command here.
func BatchReason(v Instance, op string) string {
	switch {
	case op != "start" && op != "stop" && op != "restart":
		return "不支持的批量操作"
	case v.ShutdownPending:
		return "关机未完成，请单独检查"
	case v.SetupStopAvailable || v.MediaAttached || v.Setup == "installing" || v.Setup == "waiting":
		return "挂有安装盘或正在初始化，请单独操作"
	case v.Status == "error" || v.Error != "" || v.Setup == "error":
		return "主机异常，请单独检查"
	case v.Status != "running" && v.Status != "stopped":
		return "其他操作进行中"
	case op == "start" && v.Status == "running":
		return "已在运行"
	case op != "start" && v.Status == "stopped":
		return "已关机"
	}
	return ""
}

// StartBatchItem binds a submitted action to the previewed instance under the
// manager lock. The channel reports completion, never just queue admission.
func (m *Manager) StartBatchItem(before Instance, op string) (<-chan error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return nil, m.ctx.Err()
	}
	v := m.items[before.ID]
	if v == nil || v.ID != before.ID || !v.CreatedAt.Equal(before.CreatedAt) || v.epoch != before.epoch ||
		v.Status != before.Status || v.Request != before.Request || v.Network != before.Network ||
		v.Setup != before.Setup || v.PayloadBytes != before.PayloadBytes || v.MediaAttached != before.MediaAttached ||
		v.WindowsNIC != before.WindowsNIC || v.DriverImageID != before.DriverImageID ||
		!reflect.DeepEqual(v.Ports, before.Ports) || !reflect.DeepEqual(m.attached(v.ID), before.disks) ||
		BatchReason(before, op) != "" || BatchReason(*v, op) != "" {
		return nil, ErrBatchChanged
	}
	return m.actionLocked(before.ID, op)
}
