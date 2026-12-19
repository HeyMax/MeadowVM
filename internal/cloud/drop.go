package cloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"meadowvm/internal/images"
	"meadowvm/internal/vm"
)

var errDropState = errors.New("目标已变化，请重新打开运行中的桌面")

func (m *Manager) dropPath(id string) string { return filepath.Join(m.vmDir(id), "drop.img") }

// Only discard an image after confirmed detach or guest process exit. USB
// devices are not part of the next boot, backup, migration or a snapshot.
func (m *Manager) forgetDrop(v *Instance) error {
	if err := os.Remove(m.dropPath(v.ID)); err != nil && !os.IsNotExist(err) {
		return errors.New("清理文件盘失败，请检查磁盘目录权限")
	}
	v.DropAttached = false
	v.DropBytes = 0
	v.DropCount = 0
	return nil
}
func (m *Manager) recoverDrop(v *Instance, live bool) {
	// A previous process could have exited in the middle of copying the files.
	if entries, e := os.ReadDir(m.vmDir(v.ID)); e == nil {
		for _, d := range entries {
			if d.Type().IsRegular() && strings.HasPrefix(d.Name(), ".drop-tmp-") {
				_ = os.Remove(filepath.Join(m.vmDir(v.ID), d.Name()))
			}
		}
	}
	_, err := os.Lstat(m.dropPath(v.ID))
	if os.IsNotExist(err) && !v.DropAttached {
		return
	}
	if live {
		attached, e := vm.DropAttached(m.ctx, m.spec(*v))
		if e != nil {
			v.Error = "无法核对文件盘，请在桌面检查后弹出"
			v.DropAttached = true
			return
		}
		if attached {
			v.DropAttached = true
			return
		}
		if e = vm.DetachDrop(m.ctx, m.spec(*v)); e != nil {
			v.DropAttached = true
			v.Error = "文件盘仍在使用中，请重试弹出"
			return
		}
	}
	if e := m.forgetDrop(v); e != nil {
		v.Error = e.Error()
		return
	}
	_ = m.save(v)
}

func (m *Manager) beginDrop(id string, created time.Time, remove bool) (*Instance, vm.Spec, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil || v.Status != "running" || !v.Desktop || m.ctx.Err() != nil || v.ShutdownPending || (!remove && !v.CreatedAt.Equal(created)) {
		return nil, vm.Spec{}, errDropState
	}
	if v.dropBusy {
		return nil, vm.Spec{}, errors.New("文件盘正在使用，请稍候")
	}
	if !remove && v.DropAttached {
		return nil, vm.Spec{}, errors.New("请先弹出已连接的 MEADOWDROP")
	}
	if remove && !v.DropAttached {
		return nil, vm.Spec{}, errors.New("没有已连接的文件盘")
	}
	v.dropBusy = true
	m.wg.Add(1)
	return v, m.spec(*v), nil
}
func (m *Manager) finishDrop(v *Instance, action string, err error) {
	m.mu.Lock()
	v.dropBusy = false
	outcome := "ok"
	if err != nil {
		outcome = "failed"
	}
	m.audit(action, v.ID, outcome)
	m.mu.Unlock()
	m.wg.Done()
}

func (m *Manager) Drop(ctx context.Context, id string, created time.Time, files []images.DropFile, src io.Reader) (err error) {
	if err = images.ValidateDrop(files); err != nil {
		return err
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	if int64(free(m.dir)) < (total>>30)+1 {
		return errors.New("宿主机磁盘空间不足")
	}
	v, s, err := m.beginDrop(id, created, false)
	if err != nil {
		return err
	}
	defer func() { m.finishDrop(v, "file-drop", err) }()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.ctx, cancel)
	defer func() { stop(); cancel() }()
	if live, e := vm.State(s); e != nil || !live {
		return errDropState
	}
	tmp, e := os.CreateTemp(s.Dir, ".drop-tmp-")
	if e != nil {
		return errors.New("无法创建临时文件盘")
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if e = images.WriteDrop(ctx, tmp, files, src); e != nil {
		return errors.New("文件读取中断或写入失败，未连接文件盘")
	}
	if e = tmp.Close(); e != nil {
		return errors.New("无法写入文件盘")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Publish without replacing an existing file, even if two tabs race.
	dst := m.dropPath(id)
	if e = os.Link(tmp.Name(), dst); e != nil {
		return errors.New("文件盘已存在，请刷新状态后重试")
	}
	if e = os.Remove(tmp.Name()); e != nil {
		_ = os.Remove(dst)
		return errors.New("无法发布文件盘")
	}
	if e = vm.AttachDrop(ctx, s); e != nil {
		clean, cancelClean := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelClean()
		if detachErr := vm.DetachDrop(clean, s); detachErr == nil {
			_ = os.Remove(dst)
			return errors.New("只读 USB 连接失败，请检查客机是否运行或 USB 插槽是否已满")
		}
		// Ambiguous result: retain the file and a visible recovery action.
		err = errors.New("连接状态待核实，请检查客机并弹出 MEADOWDROP")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v.DropAttached = true
	v.DropBytes = total
	v.DropCount = len(files)
	if e = m.save(v); e != nil {
		return errors.New("文件盘已发送，状态保存失败，请检查并弹出")
	}
	return err
}
func (m *Manager) EjectDrop(ctx context.Context, id string) (err error) {
	v, s, err := m.beginDrop(id, time.Time{}, true)
	if err != nil {
		return err
	}
	defer func() { m.finishDrop(v, "file-eject", err) }()
	if err = vm.DetachDrop(ctx, s); err != nil {
		return errors.New("弹出未完成，文件盘已保留，请重试")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = m.forgetDrop(v); err != nil {
		return err
	}
	if err = m.save(v); err != nil {
		return errors.New("文件盘已弹出，但状态保存失败")
	}
	return nil
}
