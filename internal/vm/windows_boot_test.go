package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Manual acceptance fixture, separate from the device-only tests. Always use
// a clean, vendor-provided interactive installer. No answer file, license,
// credentials, guest commands or setup automation are supplied by this test.
// Inspect the frames yourself. A successful QEMU launch does not certify
// Windows compatibility.
func TestWindowsPEBoot(t *testing.T) {
	path := os.Getenv("MEADOWVM_WINDOWS_TEST_ISO")
	digest := strings.ToLower(os.Getenv("MEADOWVM_WINDOWS_TEST_SHA256"))
	if path == "" || len(digest) != 64 {
		t.Skip("requires original Microsoft Windows ISO and matching SHA256")
	}
	if err := CheckWindows(); err != nil {
		t.Fatal(err)
	}
	if err := regular(path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	f.Close()
	if err != nil || fmt.Sprintf("%x", sum.Sum(nil)) != digest {
		t.Fatal("Microsoft ISO checksum mismatch")
	}
	t.Logf("verified %d bytes sha256=%s", size, digest)
	timeout := 6 * time.Minute
	hardware := os.Getenv("MEADOWVM_WINPE_HARDWARE") == "1" && os.Getenv("MEADOWVM_WINDOWS_SECURE") == "1"
	if hardware {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	s := testSpec(t)
	s.CPUs = 2
	s.MemoryMiB = 4096
	s.DiskGiB = 64
	s.SecureBoot = os.Getenv("MEADOWVM_WINDOWS_SECURE") == "1"
	s.Windows = true
	s.Desktop = true
	s.ISO = path
	s.Seed = ""
	if hardware {
		s.Payload = fixtureDisc(t, s.Dir)
		if driver := os.Getenv("MEADOWVM_WINDOWS_TEST_DRIVERS"); driver != "" {
			if err := regular(driver); err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(driver)
			if err != nil || st.Size() != 581632 {
				t.Fatal("unexpected driver media size")
			}
			data, err := os.ReadFile(driver)
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != "59aeb6a680cb7ffce6319aa76f0379cf57870b6f7b99695aa179f5fd46f5b5e3" {
				t.Fatal("unverified driver ISO")
			}
			s.DriverISO = driver
			s.WindowsNIC = "virtio"
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SSHPort = listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	if err = NewSystemDisk(ctx, s); err != nil {
		t.Fatal(err)
	}
	if hardware {
		verifyDisposableDisk(t, ctx, s)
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
	monitor, err := connect(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	var mice []struct {
		Name     string
		Absolute bool
	}
	var tpms []struct {
		ID    string
		Model string
	}
	if err = monitor.execute("query-mice", &mice); err != nil {
		t.Error(err)
	}
	if err = monitor.execute("query-tpm", &tpms); err != nil {
		t.Error(err)
	}
	if hardware {
		verifyOnlyTarget(t, monitor, s.DriverISO != "")
	}
	monitor.Close()
	t.Logf("pointing devices: %+v, TPM devices: %+v", mice, tpms)
	if err = privateDir(".local"); err != nil {
		t.Fatal(err)
	}
	out, err := os.MkdirTemp(".local", "winpe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("manual review required:", out)
	start := time.Now()
	tabSent := false
	for _, sec := range []int{2, 4, 7, 12, 20, 30, 40, 50, 60, 70, 80, 90, 100, 115, 130, 150, 180, 210, 240, 270, 300} {
		time.Sleep(time.Until(start.Add(time.Duration(sec) * time.Second)))
		data, err := Screenshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(out, fmt.Sprintf("frame-%03d.png", sec)), data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("%ds: %d bytes", sec, len(data))
		if sec == 7 {
			// One printable key at the firmware boot-from-media countdown.
			// No Enter, mouse click, installation or EULA action.
			readDesktop(t, addr, "x")
		}
		if hardware && sec >= 30 {
			reviewHardware(t, ctx, s, out)
			return
		}
		if s.SecureBoot && os.Getenv("MEADOWVM_WINPE_INSPECT") == "1" && sec >= 30 {
			if _, err := os.Stat(filepath.Join(out, "inspect")); err == nil {
				inspectGuestSecure(t, ctx, s, out)
				return
			}
		}
		// Only the operator who has reviewed the current frame may opt in
		// to a single focus movement on the initial language screen.
		if _, e := os.Stat(filepath.Join(out, "request-tab")); e == nil && sec > 30 && !tabSent {
			tabSent = true
			readDesktop(t, addr, "\t")
			time.Sleep(500 * time.Millisecond)
			focus, err := Screenshot(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(focus, data) {
				t.Fatal("no visible change after pointer and Tab input")
			}
			if err = os.WriteFile(filepath.Join(out, "focus.png"), focus, 0600); err != nil {
				t.Fatal(err)
			}
			t.Log("captured Tab focus; no selection submitted")
			break
		}
	}
	if !tabSent {
		t.Skip("frames captured only; no manual approval to check WinPE focus")
	}
}
