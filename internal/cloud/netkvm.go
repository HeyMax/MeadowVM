package cloud

import (
	"bytes"
	"context"
	"errors"
	"meadowvm/internal/images"
	"runtime"
	"time"
)

const NetKVMID = "iso-59aeb6a680cb7ffc"

func (m *Manager) PrepareNetKVM(ctx context.Context) (Media, error) {
	if runtime.GOARCH != "arm64" {
		return Media{}, errors.New("该驱动仅适用于 Windows 11 ARM64")
	}
	if !m.driverFetch.TryLock() {
		return Media{}, errors.New("正在准备网卡驱动，请稍后重试")
	}
	defer m.driverFetch.Unlock()
	m.mu.Lock()
	im, found := m.media[NetKVMID]
	m.mu.Unlock()
	if found {
		if im.SHA256 != images.NetKVMHash || im.Windows {
			return Media{}, errors.New("已存在冲突的驱动介质")
		}
		return im, m.verifyMedia(im.ID, m.mediaPath(im.ID))
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	data, err := images.DriverDisc(ctx)
	if err != nil {
		return Media{}, err
	}
	return m.Import(ctx, "NetKVM-0.1.302-arm64.iso", false, int64(len(data)), bytes.NewReader(data))
}
