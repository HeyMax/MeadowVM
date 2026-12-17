package cloud

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"meadowvm/internal/images"
	"os"
	"syscall"
	"time"
)

func (m *Manager) references(id string) int {
	count := 0
	for _, v := range m.items {
		if !v.Standalone && v.ImageID == id {
			count++
		}
	}
	return count
}
func (m *Manager) RemoveImage(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	im, ok := m.catalog[id]
	if !ok {
		return ErrMissing
	}
	if m.flights[id] != nil {
		return errors.New("该镜像正在准备中")
	}
	if m.references(id) > 0 {
		return errors.New("仍有虚拟机依赖这份基础镜像，不能清理")
	}
	path := images.Path(m.imageDir(), im)
	st, e := os.Lstat(path)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if e == nil {
		if !st.Mode().IsRegular() {
			return errors.New("镜像路径无效")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	status := m.images[id]
	status.VerifiedAt = nil
	status.Downloaded = 0
	status.Error = ""
	status.Status = "missing"
	m.audit("image-remove", id, "ok")
	return nil
}
func copyDigest(ctx context.Context, dst io.Writer, src io.Reader, im images.Image, progress func(int64, int64)) error {
	h := sha256.New()
	out := io.MultiWriter(h, dst)
	buf := make([]byte, 256<<10)
	var n int64
	var last time.Time
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		k, e := src.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > im.Size {
				return errors.New("镜像比清单中记录的文件更大")
			}
			if _, err := out.Write(buf[:k]); err != nil {
				return err
			}
			if time.Since(last) > 150*time.Millisecond {
				progress(n, im.Size)
				last = time.Now()
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if n != im.Size || fmt.Sprintf("%x", h.Sum(nil)) != im.SHA256 {
		return errors.New("大小或 SHA-256 与内置清单不符，已拒绝使用。请核对发行版本和架构。")
	}
	return nil
}
func (m *Manager) checkCache(ctx context.Context, im images.Image, progress func(int64, int64)) error {
	path := images.Path(m.imageDir(), im)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != im.Size {
		return errors.New("镜像文件大小或类型不正确，已停止使用")
	}
	if err = copyDigest(ctx, io.Discard, f, im, progress); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, current) || !st.ModTime().Equal(current.ModTime()) {
		return errors.New("校验期间镜像发生变化，请重试")
	}
	return nil
}
func (m *Manager) Verify(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	im, ok := m.catalog[id]
	if !ok {
		return ErrMissing
	}
	if m.flights[id] != nil {
		return errors.New("该镜像正在准备中")
	}
	if _, e := os.Lstat(images.Path(m.imageDir(), im)); e != nil {
		return errors.New("请先下载或导入镜像")
	}
	m.downloadLocked(id)
	return nil
}
func (m *Manager) ImportImage(ctx context.Context, id string, size int64, src io.Reader) error {
	m.mu.Lock()
	im, ok := m.catalog[id]
	if !ok {
		m.mu.Unlock()
		return ErrMissing
	}
	if m.flights[id] != nil {
		m.mu.Unlock()
		return errors.New("已有镜像任务")
	}
	if size != im.Size {
		m.mu.Unlock()
		return fmt.Errorf("文件大小不符，需要 %d 字节", im.Size)
	}
	target := images.Path(m.imageDir(), im)
	if _, e := os.Lstat(target); !os.IsNotExist(e) {
		m.mu.Unlock()
		return errors.New("本机已有这个版本。为保护现有实例，导入不会覆盖缓存。")
	}
	if int64(free(m.dir)) < (size>>30)+2 {
		m.mu.Unlock()
		return errors.New("磁盘空间不足")
	}
	f := &flight{done: make(chan struct{})}
	m.flights[id] = f
	status := m.images[id]
	status.Status = "importing"
	status.Error = ""
	status.Downloaded = 0
	m.mu.Unlock()
	run := func() error {
		tmp, e := os.CreateTemp(m.imageDir(), ".import-*")
		if e != nil {
			return e
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if e = copyDigest(ctx, tmp, src, im, func(n, _ int64) { m.mu.Lock(); status.Downloaded = n; m.mu.Unlock() }); e != nil {
			return e
		}
		if e = tmp.Chmod(0444); e != nil {
			return e
		}
		if e = tmp.Sync(); e != nil {
			return e
		}
		if e = tmp.Close(); e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return os.Link(tmp.Name(), target)
	}
	e := run()
	m.mu.Lock()
	defer m.mu.Unlock()
	if e == nil {
		now := time.Now().UTC()
		status.VerifiedAt = &now
		status.Status = "ready"
		status.Downloaded = size
	} else {
		status.Status = "error"
		status.VerifiedAt = nil
		status.Error = e.Error()
	}
	m.audit("image-import", id, status.Status)
	f.err = e
	close(f.done)
	delete(m.flights, id)
	return e
}
