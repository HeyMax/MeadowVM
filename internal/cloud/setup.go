package cloud

import (
	"context"
	"errors"
	"fmt"
	"meadowvm/scripts"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func (m *Manager) RetrySetup(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if !v.Workstation || v.Setup != "error" || v.Status != "running" {
		return errors.New("只有运行中且初始化失败的桌面实例可以重试")
	}
	v.Setup = "waiting"
	v.SetupMessage = "等待 SSH 就绪"
	return m.save(v)
}

func (m *Manager) setupLocked(v *Instance) {
	if !v.Workstation || v.ImageID != "alpine-3.25.1" || !v.Desktop || v.ISO || !v.Ready || v.Setup != "waiting" || v.Status != "running" {
		return
	}
	if m.ctx.Err() != nil {
		return
	}
	v.Setup = "installing"
	v.SetupMessage = "正在准备桌面组件，首次安装需要几分钟"
	if err := m.save(v); err != nil {
		v.Setup = "error"
		v.SetupMessage = err.Error()
		return
	}
	id := v.ID
	m.audit("desktop-install", id, "started")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Minute)
		defer cancel()
		err := m.runSetup(ctx, id)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.items[id] != v {
			return
		}
		if err != nil {
			v.Setup = "error"
			v.SetupMessage = err.Error()
			m.audit("desktop-install", id, "failed")
		} else {
			v.Setup = "ready"
			v.SetupMessage = "桌面环境已准备好"
			m.audit("desktop-install", id, "ok")
		}
		_ = m.save(v)
	}()
}
func (m *Manager) runSetup(ctx context.Context, id string) error {
	for _, tool := range []string{"python3", "curl", "tar", "ssh"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("本机缺少 %s，请装好后重试", tool)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(m.dir, ".workstation-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	script := filepath.Join(work, "desktop.sh")
	if err = os.WriteFile(script, scripts.Desktop, 0600); err != nil {
		return err
	}
	logName := filepath.Join(m.dir, "setup-"+id+".log")
	f, err := os.OpenFile(logName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	wall := filepath.Join(work, "meadow.xpm")
	bg, e := os.OpenFile(wall, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	e = scripts.Wallpaper(bg)
	_ = bg.Close()
	if e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", script, "--install", id)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "MEADOWVM_WALLPAPER="+wall, "MEADOWVM_HOME="+m.dir, "MEADOWVM_BIN="+exe, "TMPDIR="+work, "MEADOWVM_SETUP_BOOTSTRAP=1", "PYTHONNOUSERSITE=1", "PYTHONPATH=")
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("桌面安装已中断，可重试")
		}
		return fmt.Errorf("安装失败，请检查本机网络和数据目录中的 setup-%s.log 后重试", id)
	}
	return nil
}
