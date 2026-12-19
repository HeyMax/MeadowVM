package cloud

import (
	"context"
	"errors"
	"io"
	"meadowvm/internal/images"
	"os"
	"syscall"
)

// ShareImage opens only the exact catalog entry. Verify the same descriptor
// before streaming. The receiver independently hashes bytes before publishing.
func (m *Manager) ShareImage(ctx context.Context, id string, dst io.Writer) error {
	m.mu.Lock()
	im, ok := m.catalog[id]
	if !ok || im.Deprecated || m.images[id].Status != "ready" || m.flights[id] != nil {
		m.mu.Unlock()
		return errors.New("本机镜像未就绪，请先校验镜像")
	}
	path := images.Path(m.imageDir(), im)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	m.mu.Unlock()
	if err != nil {
		return errors.New("镜像不可用")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != im.Size || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("镜像文件属性异常")
	}
	progress := func(int64, int64) {}
	if err = copyDigest(ctx, io.Discard, f, im, progress); err != nil {
		return err
	}
	if dst == io.Discard {
		return nil
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	return copyDigest(ctx, dst, f, im, progress)
}

// ValidatePlacement checks the request shape without reserving local capacity.
// The chosen host applies its own admission limits when committing the request.
func (m *Manager) ValidatePlacement(q Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	im, ok := m.catalog[q.ImageID]
	if !ok || im.Deprecated || q.UseNetKVM || q.Workstation {
		return errors.New("仅支持当前目录的 Linux 云镜像")
	}
	return m.validate(q)
}
