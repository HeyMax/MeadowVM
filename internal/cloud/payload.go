package cloud

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"meadowvm/internal/images"
	"meadowvm/internal/vm"
)

func (m *Manager) buildPath(id string) string { return filepath.Join(m.vmDir(id), "build.iso") }

// No file in the ZIP is extracted or run on the host. Only a read-only CD is exposed.
func (m *Manager) Payload(ctx context.Context, id string, size int64, reader io.Reader) error {
	m.mu.Lock()
	v := m.items[id]
	if v == nil {
		m.mu.Unlock()
		return ErrMissing
	}
	if v.Status != "stopped" || !v.Desktop {
		m.mu.Unlock()
		return errors.New("请先关闭带桌面的虚拟机")
	}
	if live, e := vm.State(m.spec(*v)); e != nil || live {
		m.mu.Unlock()
		return errors.New("无法确认已关机")
	}
	dest := m.buildPath(v.ID)
	if reader == nil {
		defer m.mu.Unlock()
		if e := os.Remove(dest); e != nil && !os.IsNotExist(e) {
			return e
		}
		v.PayloadBytes = 0
		m.audit("payload-delete", id, "ok")
		return m.save(v)
	}
	if v.PayloadBytes > 0 {
		m.mu.Unlock()
		return errors.New("请先移除当前游戏测试包")
	}
	head, padding, e := images.BuildHeader(size)
	if e != nil {
		m.mu.Unlock()
		return e
	}
	if int64(free(m.dir)) < (size>>30)+2 {
		m.mu.Unlock()
		return errors.New("剩余空间不足")
	}
	v.Status = "uploading"
	m.mu.Unlock()
	defer func() { m.mu.Lock(); v.Status = "stopped"; m.mu.Unlock() }()
	tmp, e := os.CreateTemp(m.mediaDir(""), ".build-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, e = tmp.Write(head); e != nil {
		return e
	}
	n, e := io.Copy(tmp, io.LimitReader(reader, size+1))
	if e != nil {
		return e
	}
	if n != size {
		return errors.New("测试包长度不符")
	}
	archive, e := zip.NewReader(io.NewSectionReader(tmp, int64(len(head)), size), size)
	if e != nil || len(archive.File) == 0 {
		return errors.New("需要非空 ZIP 包")
	}
	for _, entry := range archive.File {
		path := strings.ReplaceAll(entry.Name, "\\", "/")
		if entry.Mode()&os.ModeSymlink != 0 || strings.Contains(path, ":") || strings.HasPrefix(path, "/") || strings.Contains("/"+path+"/", "/../") {
			return errors.New("不支持含链接或越界路径的压缩包")
		}
	}
	if _, e = tmp.Write(make([]byte, padding)); e != nil {
		return e
	}
	if e = tmp.Chmod(0400); e != nil {
		return e
	}
	if e = tmp.Sync(); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = os.Link(tmp.Name(), dest); e != nil {
		return e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v.PayloadBytes = size
	if e = m.save(v); e != nil {
		v.PayloadBytes = 0
		_ = os.Remove(dest)
		return e
	}
	m.audit("payload-add", id, "ok")
	return nil
}
func (m *Manager) Shot(ctx context.Context, id string) ([]byte, error) {
	m.mu.Lock()
	v := m.items[id]
	if v == nil {
		m.mu.Unlock()
		return nil, ErrMissing
	}
	if !v.Desktop || v.Status != "running" {
		m.mu.Unlock()
		return nil, errors.New("请先启动有图形桌面的实例")
	}
	s := m.spec(*v)
	m.mu.Unlock()
	return vm.Screenshot(ctx, s)
}

func (m *Manager) Input(ctx context.Context, id string, input vm.Input) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if !v.Desktop || v.Status != "running" {
		return errors.New("只支持正在运行的图形虚拟机")
	}
	e := vm.SendInput(ctx, m.spec(*v), input)
	if e == nil {
		m.audit("guest-input", id, "ok")
	}
	return e
}
