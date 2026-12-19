package vm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"meadowvm/internal/images"
)

func makeDropFile(t *testing.T, s Spec) string {
	t.Helper()
	p := filepath.Join(s.Dir, "drop.img")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const data = "MeadowVM, offline lab"
	if err = images.WriteDrop(context.Background(), f, []images.DropFile{{Name: "测试.txt", Size: int64(len(data))}}, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDropFileSafety(t *testing.T) {
	s := testSpec(t)
	s.Desktop = true
	img := makeDropFile(t, s)
	f, tag, err := dropFile(s)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if !strings.Contains(tag, identity(s)) {
		t.Fatal("missing guest tag")
	}
	reject := func(spec Spec) {
		t.Helper()
		if fd, _, e := dropFile(spec); e == nil {
			fd.Close()
			t.Fatal("accepted unsafe file")
		}
	}
	conflict := s
	conflict.DriverISO = img
	reject(conflict)
	conflict = s
	conflict.Volumes = []Volume{{ID: "unrelated", Path: img}}
	reject(conflict)
	if err = os.Chmod(img, 0640); err != nil {
		t.Fatal(err)
	}
	reject(s)
	if err = os.Chmod(img, 0400); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(s.Dir, "other.img")
	if err = os.Link(img, other); err != nil {
		t.Fatal(err)
	}
	reject(s)
	if err = os.Remove(img); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(other, img); err != nil {
		t.Fatal(err)
	}
	reject(s)
	if err = os.Remove(img); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(img, make([]byte, 512), 0400); err != nil {
		t.Fatal(err)
	}
	reject(s)
}

func TestDropStoppedAndInvalid(t *testing.T) {
	s := testSpec(t)
	ctx := context.Background()
	if _, err := DropAttached(ctx, s); err == nil {
		t.Fatal("accepted headless guest")
	}
	s.Desktop = true
	if err := DetachDrop(ctx, s); err != nil {
		t.Fatal(err)
	}
	if attached, err := DropAttached(ctx, s); attached || err != nil {
		t.Fatal(attached, err)
	}
	if err := AttachDrop(ctx, s); err == nil {
		t.Fatal("attached to stopped guest")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := AttachDrop(canceled, s); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Dir += "/../guest"
	if err := DetachDrop(ctx, s); err == nil {
		t.Fatal("accepted ambiguous directory")
	}
}

// Opt-in: this launches a fresh QEMU with no network devices, no guest OS,
// no user configuration and no disks other than disposable test media.
func TestDropQEMU(t *testing.T) {
	if os.Getenv("MEADOWVM_DROP_TEST") != "1" {
		t.Skip("set MEADOWVM_DROP_TEST=1 for offline QEMU smoke")
	}
	bin, machine := "qemu-system-x86_64", "q35"
	if runtime.GOARCH == "arm64" {
		bin, machine = "qemu-system-aarch64", "virt"
	}
	testDropQEMU(t, bin, machine)
	if runtime.GOARCH == "arm64" {
		if _, err := exec.LookPath("qemu-system-x86_64"); err == nil {
			t.Run("amd64", func(t *testing.T) { testDropQEMU(t, "qemu-system-x86_64", "q35,smm=off") })
		}
	}
}

func testDropQEMU(t *testing.T, bin, machine string) {
	for _, scenario := range []string{"hotplug", "rollback", "collision"} {
		t.Run(scenario, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "mvdrop-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			s := Spec{Dir: dir, ID: "v-123456789abc", Desktop: true}
			img := makeDropFile(t, s)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			args := []string{
				"-no-user-config", "-nodefaults", "-display", "none", "-monitor", "none",
				"-machine", machine, "-accel", "tcg", "-cpu", "max", "-m", "128M",
				"-nic", "none", "-uuid", identity(s), "-qmp", "unix:qmp.sock,server=on,wait=off",
			}
			if scenario != "rollback" {
				args = append(args, "-device", "qemu-xhci,id=xhci", "-device", "usb-kbd,bus=xhci.0", "-device", "usb-tablet,bus=xhci.0")
			}
			if scenario == "hotplug" {
				if err = os.WriteFile(filepath.Join(dir, "aux.img"), make([]byte, 1<<20), 0400); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-drive", "if=none,id=aux,format=raw,readonly=on,file=aux.img",
					"-device", "usb-storage,id=aux-usb,bus=xhci.0,drive=aux")
			}
			if scenario == "collision" {
				args = append(args, "-device", "usb-kbd,id="+dropUSB+",bus=xhci.0")
			}
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "LC_ALL=C"}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				if t.Failed() {
					t.Log(stderr.String())
				}
			}()
			for i := 0; i < 100; i++ {
				if c, e := connect(ctx, s); e == nil {
					c.Close()
					break
				} else if i == 99 {
					t.Fatal(e)
				}
				time.Sleep(20 * time.Millisecond)
			}
			states := func(want bool) {
				t.Helper()
				got, e := DropAttached(ctx, s)
				if e != nil || got != want {
					t.Fatalf("attached=%v, want %v: %v", got, want, e)
				}
			}
			clear := func() {
				t.Helper()
				c, e := dropMonitor(ctx, s)
				if e != nil || c == nil {
					t.Fatal(e)
				}
				defer c.Close()
				d, e := c.inspectDrop(s)
				if e != nil || d != (dropState{}) {
					t.Fatalf("orphan after cleanup: %+v %v", d, e)
				}
				if scenario == "hotplug" {
					var disks []struct {
						Device, Qdev string
						Inserted     *dropBlock
					}
					if err := c.execute("query-block", &disks); err != nil || len(disks) != 1 || disks[0].Device != "aux" ||
						disks[0].Inserted == nil || !disks[0].Inserted.RO || !strings.Contains(disks[0].Qdev, "aux-usb") {
						t.Fatal("lost or changed unrelated disk", err)
					}
				}
			}
			if scenario == "collision" {
				if !errors.Is(DetachDrop(ctx, s), errDropConflict) || !errors.Is(AttachDrop(ctx, s), errDropConflict) {
					t.Fatal("foreign USB device was modified")
				}
				return
			}
			if scenario == "rollback" {
				e := AttachDrop(ctx, s)
				if e == nil || !strings.Contains(e.Error(), "device_add") {
					t.Fatalf("expected missing xhci: %v", e)
				}
				clear()
				return
			}
			states(false)
			wrong := s
			wrong.ID = "v-987654321abc"
			if err = AttachDrop(ctx, wrong); err == nil || !strings.Contains(err.Error(), "身份") {
				t.Fatal("wrong guest accepted", err)
			}
			for round := 0; round < 2; round++ {
				if err = AttachDrop(ctx, s); err != nil {
					t.Fatal(err)
				}
				states(true)
				if err = AttachDrop(ctx, s); err != nil {
					t.Fatal("idempotent attach", err)
				}
				if round == 0 {
					if err = os.Rename(img, img+".old"); err != nil {
						t.Fatal(err)
					}
					makeDropFile(t, s)
					if err = AttachDrop(ctx, s); err == nil {
						t.Fatal("swapped file accepted")
					}
				}
				if err = DetachDrop(ctx, s); err != nil {
					t.Fatal(err)
				}
				states(false)
				if err = DetachDrop(ctx, s); err != nil {
					t.Fatal("idempotent detach", err)
				}
				clear()
			}
			// Model a guest eject: QEMU leaves an empty USB carrier and
			// an unattached backing node. A new transfer must reclaim both.
			if err = AttachDrop(ctx, s); err != nil {
				t.Fatal(err)
			}
			c, err := dropMonitor(ctx, s)
			if err != nil || c == nil {
				t.Fatal(err)
			}
			var devices []struct{ Qdev string }
			err = c.execute("query-block", &devices)
			var id string
			for _, dev := range devices {
				if strings.HasPrefix(dev.Qdev, dropQOM+"/") {
					id = dev.Qdev
				}
			}
			if err != nil || len(devices) != 2 || id == "" {
				c.Close()
				t.Fatal("unexpected removable disk", err)
			}
			err = c.dropCommand("blockdev-open-tray", map[string]any{"id": id, "force": true}, nil)
			if err == nil {
				err = c.dropCommand("blockdev-remove-medium", map[string]string{"id": id}, nil)
			}
			c.Close()
			if err != nil {
				t.Fatal("eject", err)
			}
			states(false)
			if err = AttachDrop(ctx, s); err != nil {
				t.Fatal("recover after eject", err)
			}
			states(true)
			if err = DetachDrop(ctx, s); err != nil {
				t.Fatal(err)
			}
			clear()
			t.Logf("verified read-only FAT32 hotplug, eject and reattach on %s with no NIC", bin)
		})
	}
}
