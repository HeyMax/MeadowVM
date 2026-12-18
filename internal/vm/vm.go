// Package vm runs one independent QEMU process per MeadowVM instance.
// A private Unix socket, a verified guest UUID and a file lock inherited by
// QEMU let a new manager reconnect without ever signalling a numeric PID.
package vm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type Spec struct {
	WindowsNIC, DriverISO             string
	SecureBoot                        bool
	Payload                           string
	Desktop, Windows                  bool
	ISO                               string
	Network                           string
	Ports                             []Port
	Volumes                           []Volume
	ID, Dir, Base, Seed               string
	CPUs, MemoryMiB, DiskGiB, SSHPort int
}

func DiskPath(s Spec) string { return filepath.Join(s.Dir, "system.qcow2") }
func LogPath(s Spec) string  { return filepath.Join(s.Dir, "console.log") }

type host struct {
	bin, accel, firmware string
	display              string
	persistent           bool
}

func Check() (string, error) {
	h, err := detect()
	if err != nil {
		return "", err
	}
	return h.accel, nil
}

func detect() (host, error) {
	var h host
	target := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
	if target == "" {
		return h, fmt.Errorf("不支持的 CPU 架构 %s", runtime.GOARCH)
	}
	if _, err := exec.LookPath("qemu-img"); err != nil {
		return h, fmt.Errorf("缺少 qemu-img: %w", err)
	}
	exe, err := exec.LookPath("qemu-system-" + target)
	if err != nil {
		return h, fmt.Errorf("缺少 qemu-system-%s: %w", target, err)
	}
	h.bin, err = filepath.Abs(exe)
	if err != nil {
		return h, err
	}
	if target == "aarch64" {
		paths := []string{
			filepath.Join(filepath.Dir(h.bin), "../share/qemu/edk2-aarch64-code.fd"),
			"/usr/share/qemu-efi-aarch64/QEMU_EFI.fd", "/usr/share/AAVMF/AAVMF_CODE.fd",
			"/usr/share/edk2/aarch64/QEMU_EFI.fd", "/usr/share/edk2/aarch64/QEMU_CODE.fd",
			"/usr/share/edk2-armvirt/aarch64/QEMU_EFI.fd", "/usr/share/qemu/edk2-aarch64-code.fd",
		}
		if f := os.Getenv("MEADOWVM_FIRMWARE"); f != "" {
			paths = []string{f}
		}
		for _, p := range paths {
			if real, err := filepath.EvalSymlinks(p); err == nil && regular(real) == nil {
				h.firmware, _ = filepath.Abs(real)
				break
			}
		}
		if h.firmware == "" {
			return h, errors.New("缺少 ARM64 UEFI 固件，请安装 qemu-efi-aarch64 或设置 MEADOWVM_FIRMWARE")
		}
	}
	h.accel = "tcg"
	switch runtime.GOOS {
	case "darwin":
		if supportedHVF() {
			h.accel = "hvf"
		}
	case "linux":
		if kvm, e := os.OpenFile("/dev/kvm", os.O_RDWR, 0); e == nil {
			kvm.Close()
			h.accel = "kvm"
		}
	}
	switch override := os.Getenv("MEADOWVM_ACCEL"); override {
	case "", "auto":
	case "tcg":
		h.accel = override
	default:
		if override != h.accel {
			return h, fmt.Errorf("当前主机无法使用 %q 加速", override)
		}
	}
	return h, nil
}

func regular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q 不是常规文件", path)
	}
	return nil
}

func validate(s Spec) error {
	if s.ID == "" || len(s.ID) > 128 || !filepath.IsAbs(s.Dir) || filepath.Clean(s.Dir) == "/" {
		return errors.New("无效的实例 ID 或目录，必须使用专用绝对路径")
	}
	return nil
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("实例目录 %q 必须归当前用户独占 (0700)", dir)
	}
	return nil
}

// The child inherits the open file description in stdout and stderr. On
// manager exit the kernel keeps the lock until QEMU closes those descriptors.
var errBusy = errors.New("实例正在运行或磁盘正在使用")

func lease(s Spec) (*os.File, error) {
	if err := validate(s); err != nil {
		return nil, err
	}
	if err := privateDir(s.Dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "qemu.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errBusy
		}
		return nil, err
	}
	return f, nil
}

func identity(s Spec) string {
	sum := sha256.Sum256([]byte("meadowvm-v1\x00" + s.ID + "\x00" + filepath.Clean(s.Dir)))
	sum[6] = sum[6]&0x0f | 0x50
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

func socket(s Spec) (string, error) { return endpoint(s, "qmp") }

func escape(s string) string { return strings.ReplaceAll(s, ",", ",,") }

func (h host) args(s Spec, sock string) []string {
	machine := "q35"
	// The Debian genericcloud BIOS GRUB path can stall inside emulated SMM.
	// This compatibility option applies only to x86 software emulation.
	if runtime.GOARCH == "amd64" && h.accel == "tcg" {
		machine = "q35,smm=off"
	}
	if runtime.GOARCH == "arm64" {
		machine = "virt"
		if s.Windows {
			machine = "virt,gic-version=3"
		}
		// The pinned AAVMF build stalls in WFI under Apple HVF with
		// QEMU 11.1's default virt, or with gic-version=3 forced.
		// Keep the tested machine ABI and let HVF select its GIC.
		if s.SecureBoot && h.accel == "hvf" {
			machine = "virt-9.2"
		}
	} else if s.Windows || s.SecureBoot {
		machine = "q35,smm=on"
	}
	cpu := "host"
	if h.accel == "tcg" {
		cpu = "max"
	}
	id := identity(s)
	args := []string{
		"-no-user-config", "-nodefaults", "-display", "none", "-monitor", "none",
		"-name", "meadowvm-" + id, "-uuid", id,
		"-machine", machine, "-accel", h.accel, "-cpu", cpu,
		"-smp", fmt.Sprint(s.CPUs), "-m", fmt.Sprint(s.MemoryMiB),
		"-qmp", "unix:" + escape(sock) + ",server=on,wait=off",
		"-chardev", "file,id=serial0,path=console.log,append=on", "-serial", "chardev:serial0",
		"-drive", "if=none,id=root,file=system.qcow2,format=qcow2",
	}
	boot := 1
	if s.ISO != "" {
		boot = 2
	}
	root := "virtio-blk-pci,drive=root"
	nic := "virtio-net-pci"
	if s.Windows {
		root = "nvme,drive=root,serial=" + id[:20]
		nic = "e1000e"
		if s.WindowsNIC == "virtio" {
			nic = "virtio-net-pci"
		}
	}
	args = append(args, "-device", root+",bootindex="+fmt.Sprint(boot))
	if !s.Windows && s.Seed != "" {
		args = append(args, "-drive", "if=none,id=seed,file="+escape(s.Seed)+",format=raw,readonly=on", "-device", "virtio-blk-pci,drive=seed")
	}
	if !s.Windows {
		args = append(args, "-device", "virtio-rng-pci")
	}
	args = append(args, "-netdev", s.netdev(), "-device", nic+",netdev=net0,romfile=")
	if s.graphical() {
		args = append(args, h.displayArgs(s)...)
	}
	for i, volume := range s.Volumes {
		drive := fmt.Sprintf("data%d", i)
		device := "virtio-blk-pci"
		if s.Windows {
			device = "nvme"
		}
		args = append(args, "-drive", "if=none,id="+drive+",file="+escape(volume.Path)+",format=qcow2", "-device", device+",drive="+drive+",serial="+volume.ID)
	}
	if h.persistent {
		vars := "uefi-vars.fd"
		if s.SecureBoot {
			vars = secureVars
		}
		args = append(args, "-drive", "if=pflash,format=raw,unit=0,readonly=on,file="+escape(h.firmware), "-drive", "if=pflash,format=raw,unit=1,file="+vars)
	} else if h.firmware != "" {
		args = append(args, "-bios", h.firmware)
	}
	return args
}

func Start(ctx context.Context, s Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkNetwork(); err != nil {
		return err
	}
	if err := checkWindowsDevices(s); err != nil {
		return err
	}
	if s.Windows {
		s.Seed = ""
	}
	if err := checkWindows(s); err != nil {
		return err
	}
	if s.CPUs < 1 || s.MemoryMiB < 64 || (!s.graphical() && (s.ISO != "" || s.Seed == "")) || (s.Seed != "" && !filepath.IsAbs(s.Seed)) {
		return errors.New("无效的虚拟机配置，请检查 CPU、内存和引导盘路径")
	}
	h, err := detect()
	if err != nil {
		return err
	}
	f, err := lease(s)
	if err != nil {
		return err
	}
	defer f.Close()
	files := []string{DiskPath(s)}
	if s.Seed != "" {
		files = append(files, s.Seed)
	}
	for _, file := range files {
		if err := regular(file); err != nil {
			return err
		}
	}
	if err := checkVolumes(ctx, s); err != nil {
		return err
	}
	if err := regular(LogPath(s)); err != nil && !os.IsNotExist(err) {
		return err
	}
	sock, err := socket(s)
	if err != nil {
		return err
	}
	if err = removeStaleSocket(sock); err != nil {
		return err
	}
	if err = h.prepareDesktop(ctx, s); err != nil {
		return err
	}
	offset, err := f.Seek(0, 2)
	if err != nil {
		return err
	}
	// Do not bind a long-lived VM's lifetime to the request's cancellation.
	cmd := exec.Command(h.bin, h.args(s, sock)...)
	cmd.Dir = s.Dir
	cmd.Env = []string{"LC_ALL=C", "HOME=" + s.Dir, "PATH=/usr/bin:/bin"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = f
	cmd.Stderr = f
	var release func()
	if s.Windows {
		release, err = attachTPM(s, cmd, f)
		if err != nil {
			return err
		}
	}
	if err = cmd.Start(); err != nil {
		if release != nil {
			release()
		}
		return err
	}
	if release != nil {
		cmd.ExtraFiles[0].Close()
	}
	done := make(chan error, 1)
	go func() {
		result := cmd.Wait()
		if release != nil {
			release()
		}
		done <- result
	}()
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var reason error
	for {
		select {
		case <-deadline.Done():
			// This Process is our own unreaped child, never a PID loaded from disk.
			_ = cmd.Process.Kill()
			<-done
			return fmt.Errorf("QEMU 启动未完成 (%v): %w", reason, deadline.Err())
		case e := <-done:
			return fmt.Errorf("QEMU 已退出 (%v): %s", e, lastError(f.Name(), offset))
		case <-ticker.C:
			c, e := connect(deadline, s)
			if e == nil {
				c.Close()
				if s.graphical() {
					if err = os.Chmod(h.display, 0600); err != nil {
						_ = cmd.Process.Kill()
						<-done
						return fmt.Errorf("无法启用私有图形会话: %w", err)
					}
				}
				return nil
			}
			reason = e
		}
	}
}

func lastError(path string, offset int64) string {
	f, e := os.Open(path)
	if e != nil {
		return "请查看 qemu.log"
	}
	defer f.Close()
	buffer := make([]byte, 2048)
	n, _ := f.ReadAt(buffer, offset)
	return strings.TrimSpace(string(buffer[:n]))
}
