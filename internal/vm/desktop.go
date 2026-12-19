package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

func (s Spec) graphical() bool { return s.Desktop || s.Windows }

// DisplaySocket is a local RFB endpoint. Its parent directory is owned by the
// launching user and mode 0700. Never forward it to unauthenticated clients.
func DisplaySocket(s Spec) (string, error) {
	if !s.graphical() {
		return "", errors.New("实例未启用图形控制台")
	}
	if err := validate(s); err != nil {
		return "", err
	}
	if err := privateDir(s.Dir); err != nil {
		return "", err
	}
	return endpoint(s, "vnc")
}

func endpoint(s Spec, kind string) (string, error) {
	if err := validate(s); err != nil {
		return "", err
	}
	path := filepath.Join(s.Dir, kind+".sock")
	if len(path) <= 100 {
		return path, nil
	}
	short := filepath.Join("/tmp", fmt.Sprintf("meadowvm-%d", os.Geteuid()))
	if err := privateDir(short); err != nil {
		return "", err
	}
	name := identity(s)
	if kind != "qmp" {
		name += "-" + kind
	}
	return filepath.Join(short, name+".sock"), nil
}

func removeStaleSocket(path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSocket == 0 {
		return errors.New("套接字地址已被普通文件占用")
	}
	c, err := net.DialTimeout("unix", path, 300*time.Millisecond)
	if err == nil {
		c.Close()
		return errBusy
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	return os.Remove(path)
}

func checkWindowsDevices(s Spec) error {
	if !s.Windows && (s.WindowsNIC != "" || s.DriverISO != "") {
		return errors.New("网卡选择和驱动盘仅适用于 Windows")
	}
	if s.WindowsNIC != "" && s.WindowsNIC != "e1000e" && s.WindowsNIC != "virtio" {
		return errors.New("Windows 网卡类型无效")
	}
	if s.DriverISO != "" {
		if !filepath.IsAbs(s.DriverISO) || filepath.Clean(s.DriverISO) != s.DriverISO || s.DriverISO == s.ISO || s.DriverISO == s.Payload || s.DriverISO == s.Base || s.DriverISO == s.Seed || s.DriverISO == DiskPath(s) {
			return errors.New("驱动盘需要独立绝对路径")
		}
		if err := regular(s.DriverISO); err != nil {
			return fmt.Errorf("无法读取 Windows 驱动盘: %w", err)
		}
	}
	return nil
}
func checkWindows(s Spec) error {
	if s.Windows && (s.CPUs < 2 || s.MemoryMiB < 4096 || s.DiskGiB < 64) {
		return errors.New("Windows 11 至少需要 2 核、4096 MiB 内存和 64 GiB 系统盘")
	}
	return nil
}

// NewSystemDisk starts an ISO installation without an image backing chain.
func NewSystemDisk(ctx context.Context, s Spec) error {
	if !s.graphical() {
		return errors.New("安装盘模式需要图形控制台")
	}
	if err := checkWindows(s); err != nil {
		return err
	}
	f, err := lease(s)
	if err != nil {
		return err
	}
	defer f.Close()
	return NewVolume(ctx, DiskPath(s), s.DiskGiB)
}

func (h *host) prepareDesktop(ctx context.Context, s Spec) error {
	if s.SecureBoot && !s.graphical() {
		return errors.New("安全启动需要图形实例")
	}
	if s.Payload != "" {
		if !s.graphical() || !filepath.IsAbs(s.Payload) || s.Payload == s.Seed || s.Payload == s.ISO || s.Payload == DiskPath(s) || s.Payload == s.Base {
			return errors.New("数据光盘需要独立的绝对路径和图形控制台")
		}
		if err := regular(s.Payload); err != nil {
			return fmt.Errorf("无法读取数据光盘: %w", err)
		}
	}
	if !s.graphical() {
		return nil
	}
	vnc, err := DisplaySocket(s)
	if err != nil {
		return err
	}
	if err = removeStaleSocket(vnc); err != nil {
		return err
	}
	h.display = vnc
	if s.ISO != "" {
		if !filepath.IsAbs(s.ISO) {
			return errors.New("安装介质必须使用绝对路径")
		}
		if err := regular(s.ISO); err != nil {
			return fmt.Errorf("无法读取安装介质: %w", err)
		}
	}
	if s.Windows {
		if err := checkWindows(s); err != nil {
			return err
		}
		disk, err := inspectVolume(ctx, DiskPath(s))
		if err != nil {
			return err
		}
		if disk.Size < 64<<30 {
			return errors.New("Windows 系统盘的实际容量不足 64 GiB")
		}
	}
	if s.SecureBoot {
		return h.configureSecure(s)
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, secureVars)); !os.IsNotExist(err) {
		return errors.New("安全启动实例不能自动切换到普通固件")
	}
	if s.Windows || (s.Seed == "" && runtime.GOARCH == "arm64") {
		return h.prepareUEFI(s)
	}
	return nil
}

type firmwarePair struct{ code, vars string }

// CheckWindows checks local emulator dependencies, not the guest edition,
// enrolled Secure Boot keys, Windows licensing or OS compatibility.
func CheckWindows() error {
	h, err := detect()
	if err != nil {
		return err
	}
	if _, err = exec.LookPath("swtpm"); err != nil {
		return errors.New("Windows 11 需要安装 swtpm，提供虚拟 TPM 2.0")
	}
	_, err = h.findUEFI(true)
	return err
}

func (h *host) prepareUEFI(s Spec) error {
	pair, err := h.findUEFI(s.Windows)
	if err != nil {
		return err
	}
	if err = copyVars(pair.vars, filepath.Join(s.Dir, "uefi-vars.fd")); err != nil {
		return err
	}
	h.firmware = pair.code
	h.persistent = true
	return nil
}

func (h host) findUEFI(windows bool) (firmwarePair, error) {
	shared := filepath.Join(filepath.Dir(h.bin), "../share/qemu")
	var pairs []firmwarePair
	if runtime.GOARCH == "arm64" {
		pairs = []firmwarePair{
			{"/usr/share/AAVMF/AAVMF_CODE.fd", "/usr/share/AAVMF/AAVMF_VARS.fd"},
			{"/usr/share/edk2/aarch64/QEMU_CODE.fd", "/usr/share/edk2/aarch64/QEMU_VARS.fd"},
			{"/usr/share/edk2-armvirt/aarch64/QEMU_EFI.fd", "/usr/share/edk2-armvirt/aarch64/vars-template-pflash.raw"},
			{filepath.Join(shared, "edk2-aarch64-code.fd"), filepath.Join(shared, "edk2-arm-vars.fd")},
		}
		if windows {
			ms := firmwarePair{"/usr/share/AAVMF/AAVMF_CODE.ms.fd", "/usr/share/AAVMF/AAVMF_VARS.ms.fd"}
			pairs = append([]firmwarePair{ms}, pairs...)
		}
	} else {
		pairs = []firmwarePair{
			{"/usr/share/OVMF/OVMF_CODE_4M.ms.fd", "/usr/share/OVMF/OVMF_VARS_4M.ms.fd"},
			{"/usr/share/OVMF/OVMF_CODE_4M.secboot.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},
			{"/usr/share/OVMF/OVMF_CODE.secboot.fd", "/usr/share/OVMF/OVMF_VARS.fd"},
			{"/usr/share/edk2/ovmf/OVMF_CODE.secboot.fd", "/usr/share/edk2/ovmf/OVMF_VARS.secboot.fd"},
			{filepath.Join(shared, "edk2-x86_64-secure-code.fd"), filepath.Join(shared, "edk2-i386-vars.fd")},
		}
	}
	if code, vars := os.Getenv("MEADOWVM_FIRMWARE"), os.Getenv("MEADOWVM_VARS"); code != "" || vars != "" {
		if code == "" {
			code = h.firmware
		}
		if vars == "" {
			for _, pair := range pairs {
				if pair.code == code {
					vars = pair.vars
					break
				}
			}
		}
		pairs = []firmwarePair{{code, vars}}
	}
	for _, p := range pairs {
		code, e := filepath.EvalSymlinks(p.code)
		if e != nil || !filepath.IsAbs(code) || regular(code) != nil {
			continue
		}
		template, e := filepath.EvalSymlinks(p.vars)
		if e != nil || !filepath.IsAbs(template) || regular(template) != nil {
			continue
		}
		codeStat, ce := os.Stat(code)
		varsStat, ve := os.Stat(template)
		if ce != nil || ve != nil || codeStat.Size() == 0 || varsStat.Size() == 0 || os.SameFile(codeStat, varsStat) {
			continue
		}
		// QEMU virt exposes two 64 MiB pflash banks. Smaller raw BIOS
		// images can work via -bios, but cannot replace a pflash pair.
		if runtime.GOARCH == "arm64" && (codeStat.Size() != 64<<20 || varsStat.Size() != 64<<20) {
			continue
		}
		return firmwarePair{code, template}, nil
	}
	return firmwarePair{}, errors.New("未找到匹配的 UEFI 固件和变量模板，请安装 AAVMF/OVMF 或配置 MEADOWVM_FIRMWARE 和 MEADOWVM_VARS")
}

func copyVars(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if st.Size() <= 0 || st.Size() > 128<<20 {
		return errors.New("UEFI 变量模板容量异常")
	}
	if prior, e := os.Lstat(dst); e == nil {
		if !prior.Mode().IsRegular() || prior.Size() != st.Size() || prior.Mode().Perm()&0077 != 0 {
			return errors.New("已有 UEFI 变量文件与模板不兼容，拒绝重置")
		}
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".uefi-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = io.CopyN(tmp, in, st.Size()); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	return os.Link(tmp.Name(), dst)
}

func (h host) displayArgs(s Spec) []string {
	gpu := "VGA"
	if runtime.GOARCH == "arm64" {
		gpu = "virtio-gpu-pci"
		if s.Windows {
			gpu = "ramfb"
		}
	}
	controller := "qemu-xhci,id=xhci"
	// Leave a hotplug port with keyboard, tablet and multiple virtual CDs.
	if s.DriverISO != "" || (s.ISO != "" && s.Payload != "") {
		controller += ",p2=8,p3=8"
	}
	args := []string{
		"-vnc", "unix:" + escape(h.display),
		"-device", gpu,
		"-device", controller,
		"-device", "usb-kbd,bus=xhci.0",
		"-device", "usb-tablet,bus=xhci.0",
	}
	if s.ISO != "" {
		args = append(args, "-drive", "if=none,id=installer,format=raw,media=cdrom,readonly=on,file="+escape(s.ISO),
			"-device", "usb-storage,bus=xhci.0,drive=installer,bootindex=1")
	}
	if s.Payload != "" {
		args = append(args, "-drive", "if=none,id=payload,format=raw,media=cdrom,readonly=on,file="+escape(s.Payload), "-device", "usb-storage,bus=xhci.0,drive=payload")
	}
	if s.DriverISO != "" {
		args = append(args, "-drive", "if=none,id=drivers,format=raw,media=cdrom,readonly=on,file="+escape(s.DriverISO), "-device", "usb-storage,bus=xhci.0,drive=drivers")
	}
	if s.Windows {
		tpm := "tpm-crb"
		if runtime.GOARCH == "arm64" {
			tpm = "tpm-tis-device"
			// HVF rejects mapping QEMU's optional small ACPI PPI RAM region
			// on 16 KiB hosts. Keep the TPM 2.0 device and its permanent state.
			if h.accel == "hvf" && os.Getpagesize() > 4096 {
				tpm += ",ppi=off"
			}
		}
		args = append(args, "-chardev", "socket,id=chrtpm,fd=3", "-tpmdev", "emulator,id=tpm0,chardev=chrtpm", "-device", tpm+",tpmdev=tpm0")
	}
	if runtime.GOARCH == "amd64" && (s.Windows || s.SecureBoot) {
		args = append(args, "-global", "driver=cfi.pflash01,property=secure,value=on")
	}
	return args
}
