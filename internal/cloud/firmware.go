package cloud

import (
	"context"
	"errors"
	"meadowvm/internal/vm"
	"time"
)

// Preparation changes the pinned store for NEW guests, never the NVRAM or
// TPM state of a pre-existing guest.
func (m *Manager) PrepareSecureBoot() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.host.SecureBootPreparing {
		return errors.New("安全启动固件已在准备中")
	}
	if m.host.SecureBootProblem == "" {
		return nil
	}
	m.host.SecureBootPreparing = true
	m.host.SecureBootError = ""
	m.audit("firmware-prepare", m.host.Arch, "started")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Minute)
		defer cancel()
		e := vm.PrepareSecureBoot(ctx)
		if e == nil {
			e = vm.CheckSecureBoot()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.host.SecureBootPreparing = false
		if e != nil {
			m.host.SecureBootError = e.Error()
			m.audit("firmware-prepare", m.host.Arch, "failed")
			return
		}
		m.host.SecureBootProblem = ""
		m.host.SecureBootError = ""
		m.audit("firmware-prepare", m.host.Arch, "ok")
	}()
	return nil
}
