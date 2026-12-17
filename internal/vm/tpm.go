package vm

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Each QEMU/swtpm pair owns the two ends of a private stream. There is no
// pathname or TCP listener. swtpm exits on QEMU disconnect even when the
// original manager has exited. Its inherited log descriptor keeps the VM
// lease locked until TPM state has been flushed.
func attachTPM(s Spec, qemu *exec.Cmd, log *os.File) (release func(), err error) {
	exe, err := exec.LookPath("swtpm")
	if err != nil {
		return nil, errors.New("Windows 11 需要 swtpm 2.0 模拟器，请先安装 swtpm")
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return nil, err
	}
	state := filepath.Join(s.Dir, "tpm")
	if err = privateDir(state); err != nil {
		return nil, err
	}
	ends, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(ends[0])
	syscall.CloseOnExec(ends[1])
	control := os.NewFile(uintptr(ends[0]), "swtpm-control")
	client := os.NewFile(uintptr(ends[1]), "qemu-tpm")
	defer control.Close()
	cmd := exec.Command(exe, "socket", "--tpm2", "--tpmstate", "dir=.,mode=0600", "--ctrl", "type=unixio,clientfd=3,terminate", "--terminate")
	cmd.Dir = state
	cmd.Env = qemu.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.ExtraFiles = []*os.File{control}
	if err = cmd.Start(); err != nil {
		client.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	qemu.ExtraFiles = []*os.File{client}
	return func() {
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}, nil
}
