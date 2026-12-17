package vm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDesktopFlags(t *testing.T) {
	s := testSpec(t)
	s.Desktop = true
	vnc, err := DisplaySocket(s)
	if err != nil {
		t.Fatal(err)
	}
	h := host{accel: "tcg", display: vnc}
	args := strings.Join(h.args(s, "qmp.sock"), " ")
	for _, flag := range []string{"-vnc unix:" + vnc, "usb-kbd", "usb-tablet", "virtio-blk-pci,drive=seed", "127.0.0.1:"} {
		if !strings.Contains(args, flag) {
			t.Fatal(flag, args)
		}
	}
	if strings.Contains(args, "-vnc :") {
		t.Fatal(args)
	}
	s.Windows = true
	if err := checkWindows(s); err == nil {
		t.Fatal("accepted undersized Windows machine")
	}
	s.CPUs = 2
	s.MemoryMiB = 4096
	s.DiskGiB = 64
	s.ISO = "/example,readonly=off.iso"
	h.persistent = true
	args = strings.Join(h.args(s, "qmp.sock"), " ")
	for _, flag := range []string{"-vnc unix:", "-device nvme,drive=root", "media=cdrom,readonly=on", "usb-storage", "-tpmdev emulator", "if=pflash", "uefi-vars.fd", "example,,readonly=off.iso"} {
		if !strings.Contains(args, flag) {
			t.Fatal(flag, args)
		}
	}
	for _, bad := range []string{"drive=seed", "virtio-blk", "smm=off"} {
		if strings.Contains(args, bad) {
			t.Fatal(bad, args)
		}
	}
}

func TestFirmwarePersistence(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "template"), filepath.Join(dir, "vars")
	if err := os.WriteFile(src, []byte("AAAA"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyVars(src, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("BIOS"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyVars(src, dst); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "BIOS" {
		t.Fatal(err, string(data))
	}
	if err := os.WriteFile(src, []byte("longer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyVars(src, dst); err == nil {
		t.Fatal("incompatible template accepted")
	}
}

func TestDesktopIntegration(t *testing.T) {
	if os.Getenv("MEADOWVM_DESKTOP_TEST") != "1" {
		t.Skip("set MEADOWVM_DESKTOP_TEST=1 to use local QEMU and swtpm")
	}
	t.Run("linux", func(t *testing.T) { desktopTest(t, false) })
	t.Run("windows-devices", func(t *testing.T) { desktopTest(t, true) })
}

func desktopTest(t *testing.T, windows bool) {
	s := testSpec(t)
	s.Seed = ""
	s.Desktop = true
	s.Windows = windows
	s.SecureBoot = windows && os.Getenv("MEADOWVM_WINDOWS_SECURE") == "1"
	s.ISO = filepath.Join(s.Dir, "removable.iso")
	s.Payload = filepath.Join(s.Dir, "payload.iso")
	if err := os.WriteFile(s.Payload, make([]byte, 1<<20), 0400); err != nil {
		t.Fatal(err)
	}
	if windows {
		s.CPUs = 2
		s.MemoryMiB = 4096
		s.DiskGiB = 64
	}
	address, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SSHPort = address.Addr().(*net.TCPAddr).Port
	address.Close()
	if err = os.WriteFile(s.ISO, make([]byte, 2<<20), 0400); err != nil {
		t.Fatal(err)
	}
	if external := os.Getenv("MEADOWVM_TEST_ISO"); external != "" && !windows {
		s.ISO = external
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err = NewSystemDisk(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err = NewSystemDisk(ctx, s); !errors.Is(err, os.ErrExist) {
		t.Fatal("disk overwrite", err)
	}
	info, err := inspect(ctx, DiskPath(s), false)
	if err != nil || !info.standalone() || info.Size != int64(s.DiskGiB)<<30 {
		t.Fatal(err, info)
	}
	if err = Start(ctx, s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Stop(context.Background(), s, true); err != nil {
			t.Error(err)
		}
	})
	addr, err := DisplaySocket(s)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(addr)
	if err != nil || st.Mode().Perm() != 0600 || st.Mode()&os.ModeSocket == 0 {
		t.Fatal(st, err)
	}
	time.Sleep(3 * time.Second)
	if windows && runtime.GOARCH == "amd64" {
		time.Sleep(10 * time.Second)
	}
	readDesktop(t, addr, "")
	shot, err := Screenshot(ctx, s)
	if err != nil {
		t.Fatal("screendump", err)
	}
	img, err := png.Decode(bytes.NewReader(shot))
	if err != nil {
		t.Fatal("PNG decode", err)
	}
	t.Log("PNG", img.Bounds(), len(shot), "bytes")
	if files, _ := filepath.Glob(filepath.Join(s.Dir, ".frame-*")); len(files) > 0 {
		t.Fatal("screenshot files remain", files)
	}
	c, err := connect(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	var vnc struct {
		Enabled bool
		Family  string
	}
	if err = c.execute("query-vnc", &vnc); err != nil || !vnc.Enabled || vnc.Family != "unix" {
		t.Fatal(vnc, err)
	}
	var blocks []struct {
		Device   string
		Inserted struct{ RO bool }
	}
	if err = c.execute("query-block", &blocks); err != nil {
		t.Fatal(err)
	}
	found, payload := false, false
	for _, b := range blocks {
		if b.Device == "payload" && b.Inserted.RO {
			payload = true
		}
		if b.Device == "installer" && b.Inserted.RO {
			found = true
		}
	}
	if !found || !payload {
		t.Fatal("missing read-only installation media", blocks)
	}
	if windows {
		var devices []struct{ ID string }
		if err = c.execute("query-tpm", &devices); err != nil || len(devices) != 1 {
			t.Fatal("TPM", err, devices)
		}
		t.Log("TPM attached", devices[0].ID)
	}
	c.Close()
	if !windows && os.Getenv("MEADOWVM_TEST_ISO") != "" {
		time.Sleep(12 * time.Second)
		data, err := Screenshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		before, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		// Type a non-secret marker without submitting it. Check the firmware
		// did not simply leave a static splash screen as the kernel booted.
		readDesktop(t, addr, "meadowvm")
		afterBytes, err := Screenshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		after, err := png.Decode(bytes.NewReader(afterBytes))
		if err != nil {
			t.Fatal(err)
		}
		changed := 0
		for y := 0; y < before.Bounds().Dy(); y++ {
			for x := 0; x < before.Bounds().Dx(); x++ {
				if before.At(x, y) != after.At(x, y) {
					changed++
				}
			}
		}
		if changed < 100 {
			t.Fatalf("VNC keyboard did not update tty1, changed pixels=%d", changed)
		}
		t.Log("VNC keyboard changed pixels", changed)
		output, _ := os.ReadFile(LogPath(s))
		if len(output) > 700 {
			output = output[len(output)-700:]
		}
		t.Logf("ISO serial tail %q", output)
	}
	if err = Stop(ctx, s, true); err != nil {
		t.Fatal(err)
	}
	if windows {
		files, err := os.ReadDir(filepath.Join(s.Dir, "tpm"))
		if err != nil || len(files) == 0 {
			t.Fatal("no persistent TPM state", files, err)
		}
		t.Log("TPM state", files)
	}
	// Reopen without the installer from another process. Stop must also
	// release the TPM helper after the original process has gone away.
	s.ISO = ""
	state, _ := json.Marshal(s)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDetachedStart$")
	child.Env = append(os.Environ(), "MEADOWVM_QEMU_TEST=1", "MEADOWVM_TEST_VM="+string(state))
	if data, err := child.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	if runtime.GOARCH == "arm64" || windows {
		vars := "uefi-vars.fd"
		if s.SecureBoot {
			vars = secureVars
		}
		if err = regular(filepath.Join(s.Dir, vars)); err != nil {
			t.Fatal(err)
		}
	}
	if !Running(s) {
		t.Fatal("VM exited after manager shutdown")
	}
	if err = Stop(ctx, s, true); err != nil {
		t.Fatal(err)
	}
	if ok, e := State(s); e != nil || ok {
		t.Fatal("lease still active", ok, e)
	}
}

// Negotiate a standard RFB session and request a real raw rectangle. This
// exercises the same path as a browser bridge, with no TCP listener.
func readDesktop(t *testing.T, addr, input string) {
	t.Helper()
	c, err := net.DialTimeout("unix", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	read := func(n int) []byte {
		if n < 0 || n > 64<<20 {
			t.Fatalf("unsafe RFB size %d", n)
		}
		b := make([]byte, n)
		if _, e := io.ReadFull(c, b); e != nil {
			t.Fatal(e)
		}
		return b
	}
	write := func(b ...byte) {
		if _, e := c.Write(b); e != nil {
			t.Fatal(e)
		}
	}
	if version := string(read(12)); version != "RFB 003.008\n" {
		t.Fatal(version)
	}
	write([]byte("RFB 003.008\n")...)
	if choices := read(int(read(1)[0])); len(choices) != 1 || choices[0] != 1 {
		t.Fatal(choices)
	}
	write(1)
	if binary.BigEndian.Uint32(read(4)) != 0 {
		t.Fatal("RFB authentication failed")
	}
	write(1)
	init := read(24)
	read(int(binary.BigEndian.Uint32(init[20:])))
	w, h, bpp := int(binary.BigEndian.Uint16(init)), int(binary.BigEndian.Uint16(init[2:])), int(init[4])/8
	if w == 0 || h == 0 || bpp <= 0 {
		t.Fatal(w, h, bpp)
	}
	write(2, 0, 0, 1, 0, 0, 0, 0)
	write(3, 0, 0, 0, 0, 0, init[0], init[1], init[2], init[3])
	header := read(4)
	if header[0] != 0 || binary.BigEndian.Uint16(header[2:]) == 0 {
		t.Fatal("no framebuffer", header)
	}
	count := int(binary.BigEndian.Uint16(header[2:]))
	nonzero := 0
	for i := 0; i < count; i++ {
		rect := read(12)
		dx, dy := int(binary.BigEndian.Uint16(rect[4:])), int(binary.BigEndian.Uint16(rect[6:]))
		if binary.BigEndian.Uint32(rect[8:]) != 0 {
			t.Fatal("non-raw RFB rectangle")
		}
		for _, v := range read(dx * dy * bpp) {
			if v != 0 {
				nonzero++
			}
		}
	}
	write(5, 0, 0, 40, 0, 40)
	if input == "" {
		write(4, 1, 0, 0, 0, 0, 0xff, 0x0d)
		write(4, 0, 0, 0, 0, 0, 0xff, 0x0d)
	} else if input == "\t" {
		// Tab changes focus only. No Return key or pointer button.
		write(4, 1, 0, 0, 0, 0, 0xff, 0x09)
		write(4, 0, 0, 0, 0, 0, 0xff, 0x09)
		time.Sleep(250 * time.Millisecond)
	} else {
		for _, b := range []byte(input) {
			write(4, 1, 0, 0, 0, 0, 0, b)
			write(4, 0, 0, 0, 0, 0, 0, b)
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Logf("RFB 3.8 framebuffer %dx%d, nonzero bytes: %d", w, h, nonzero)
	if nonzero == 0 {
		t.Fatal(fmt.Sprintf("blank framebuffer after 3s (%dx%d)", w, h))
	}
}

func TestPayloadAndScreenshot(t *testing.T) {
	s := testSpec(t)
	s.Payload = "relative.iso"
	var h host
	if err := h.prepareDesktop(context.Background(), s); err == nil {
		t.Fatal("headless payload")
	}
	s.Desktop = true
	if err := h.prepareDesktop(context.Background(), s); err == nil {
		t.Fatal("relative payload")
	}
	s.Payload = filepath.Join(s.Dir, "payload.iso")
	if err := os.Symlink(s.Seed, s.Payload); err != nil {
		t.Fatal(err)
	}
	if err := h.prepareDesktop(context.Background(), s); err == nil {
		t.Fatal("symlink payload")
	}
	if _, err := Screenshot(context.Background(), s); err == nil {
		t.Fatal("stopped screenshot")
	}
	good := []byte("P6\n# QEMU\n2 1\n255\n\x20\x01\x02\x03\x04\x05")
	data, err := readFrame(bytes.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := img.At(0, 0).RGBA()
	if r>>8 != 32 {
		t.Fatal("whitespace in pixel discarded")
	}
	if _, err := readFrame(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"P6\n99999 99999\n255\n", "P6\n10 1\n255\nabc", "P3\n1 1\n255\n123"} {
		if _, err := readFrame(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
