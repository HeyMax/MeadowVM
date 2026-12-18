package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

type macGuest struct {
	mu        sync.Mutex
	refreshed time.Time
	last      macState
	child     *exec.Cmd
}
type macState struct {
	Phase      string  `json:"phase"`
	Available  bool    `json:"available"`
	Reason     string  `json:"reason"`
	Installed  bool    `json:"installed"`
	Installing bool    `json:"installing"`
	Running    bool    `json:"running"`
	Progress   float64 `json:"progress"`
	Version    string  `json:"version"`
	Model      string  `json:"model"`
	Error      string  `json:"error"`
}

func macHelper() (string, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return "", errors.New("本机安装 macOS 需要受支持的 Apple Silicon Mac。")
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	path := filepath.Join(filepath.Dir(exe), "meadowvm-macos")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Mode().Perm()&0111 == 0 {
		return "", errors.New("需要含原生虚拟化组件的 MeadowVM Mac 版。")
	}
	return path, nil
}
func nativeEnvironment() []string {
	env := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "__CF_USER_TEXT_ENCODING", "MEADOWVM_HOME"} {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return env
}
func (m *macGuest) status() macState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.refreshed) < 8*time.Second {
		return m.last
	}
	s := macState{}
	path, e := macHelper()
	if e != nil {
		s.Reason = e.Error()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "--status")
		cmd.Env = nativeEnvironment()
		b, e := cmd.Output()
		if e != nil || json.Unmarshal(b, &s) != nil {
			s = macState{Reason: "无法读取 Apple 虚拟化状态。"}
		}
	}
	m.last = s
	m.refreshed = time.Now()
	return s
}
func (m *macGuest) open() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path, e := macHelper()
	if e != nil {
		return e
	}
	if m.child != nil {
		return errors.New("macOS 管理窗口已经打开。")
	}
	cmd := exec.Command(path, "--open")
	cmd.Env = nativeEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return errors.New("打开 macOS 管理窗口失败")
	}
	m.child = cmd
	m.refreshed = time.Time{}
	go func() { _ = cmd.Wait(); m.mu.Lock(); m.child = nil; m.refreshed = time.Time{}; m.mu.Unlock() }()
	return nil
}
