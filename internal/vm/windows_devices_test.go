package vm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsDevices(t *testing.T) {
	s := testSpec(t)
	s.Windows = true
	s.Seed = ""
	s.ISO = filepath.Join(s.Dir, "installer.iso")
	s.Payload = filepath.Join(s.Dir, "build.iso")
	h := host{display: "private.sock", accel: "tcg"}
	defaults := strings.Join(h.args(s, "qmp.sock"), " ")
	if !strings.Contains(defaults, "e1000e,netdev=net0") || strings.Contains(defaults, "drive=drivers") {
		t.Fatalf("changed legacy device layout: %s", defaults)
	}
	s.WindowsNIC = "e1000e"
	if got := strings.Join(h.args(s, "qmp.sock"), " "); got != defaults {
		t.Fatal("omitted adapter must match explicit e1000e")
	}
	s.WindowsNIC = "virtio"
	s.DriverISO = filepath.Join(s.Dir, "net,win11.iso")
	if err := os.WriteFile(s.DriverISO, []byte("driver-test"), 0400); err != nil {
		t.Fatal(err)
	}
	if err := checkWindowsDevices(s); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(h.args(s, "qmp.sock"), " ")
	for _, want := range []string{"virtio-net-pci,netdev=net0,romfile=", "usb-storage,bus=xhci.0,drive=installer,bootindex=1", "usb-storage,bus=xhci.0,drive=payload", "usb-storage,bus=xhci.0,drive=drivers", "id=drivers,format=raw,media=cdrom,readonly=on,file=", "net,,win11.iso", "restrict=on"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if strings.Count(text, "media=cdrom,readonly=on") != 3 || strings.Contains(text, "e1000e") {
		t.Fatal("drive or network mismatch")
	}
	s.ISO = ""
	text = strings.Join(h.args(s, "qmp.sock"), " ")
	if strings.Contains(text, "drive=installer") || !strings.Contains(text, "drive=drivers") || !strings.Contains(text, "bootindex=1") {
		t.Fatal("ejecting installer must preserve driver media and root boot")
	}
}

func TestRejectMixedWindowsDevices(t *testing.T) {
	s := testSpec(t)
	s.WindowsNIC = "virtio"
	if checkWindowsDevices(s) == nil {
		t.Fatal("accepted Windows-only controls for Linux")
	}
	s.Windows = true
	s.WindowsNIC = "virtio,netdev=other"
	if checkWindowsDevices(s) == nil {
		t.Fatal("accepted custom arguments")
	}
	s.WindowsNIC = "virtio"
	alias := filepath.Join(s.Dir, "driver-alias.iso")
	if err := os.Symlink(s.Seed, alias); err != nil {
		t.Fatal(err)
	}
	s.ISO = filepath.Join(s.Dir, "installer.iso")
	s.Payload = filepath.Join(s.Dir, "build.iso")
	for _, bad := range []string{"relative.iso", s.Dir, s.ISO, s.Payload, DiskPath(s), alias, s.Seed, s.Base} {
		s.DriverISO = bad
		if checkWindowsDevices(s) == nil {
			t.Errorf("accepted invalid path %q", bad)
		}
	}
}
