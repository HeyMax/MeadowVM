package vm

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"meadowvm/internal/images"
)

// Keep this test off by default. It only ever targets this run's blank VM.
// No product key, disk operations, answer file, network or installer automation.
func fixtureDisc(t *testing.T, dir string) string {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	file, err := zw.Create("README.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("MeadowVM read-only game transfer smoke fixture.\r\n")); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	header, pad, err := images.BuildHeader(int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "build.iso")
	data := append(header, b.Bytes()...)
	data = append(data, make([]byte, pad)...)
	if err = os.WriteFile(path, data, 0400); err != nil {
		t.Fatal(err)
	}
	t.Logf("test-only BUILD.ZIP %d bytes", b.Len())
	return path
}

// Each numbered marker must be created after visually checking the preceding
// screenshot. No marker contents are used as guest input.
func reviewHardware(t *testing.T, ctx context.Context, s Spec, dir string) {
	t.Helper()
	commands := map[string]string{
		"secure":     "reg query hklm\\system\\currentcontrolset\\control\\secureboot\\state /v uefisecurebootenabled",
		"tpm":        "pnputil /enum-devices /class securitydevices /connected",
		"tpmtool":    "tpmtool getdeviceinformation",
		"nvme":       "pnputil /enum-devices /class scsiadapter /connected",
		"drives":     "pnputil /enum-devices /class diskdrive /connected",
		"display":    "pnputil /enum-devices /class display /connected",
		"net":        "pnputil /enum-devices /class net /connected",
		"missing":    "pnputil /enum-devices /problem 28",
		"pcidevices": "reg query hklm\\system\\currentcontrolset\\enum\\pci",
		"usbdevices": "reg query hklm\\system\\currentcontrolset\\enum\\usb",
		"interfaces": "netsh interface show interface",
		"disks":      "echo list disk|diskpart",
		"volumes":    "echo list volume|diskpart",
		"cmd-close":  "exit",
	}
	for _, drive := range []string{"c", "d", "e", "f", "g", "h"} {
		commands["disc-"+drive] = "dir " + drive + ":\\"
		commands["about-"+drive] = "type " + drive + ":\\about.txt"
		if s.DriverISO != "" {
			commands["driver-"+drive] = "drvload " + drive + ":\\netkvm.inf"
		}
	}
	send := func(key string) {
		if err := SendInput(ctx, s, Input{Key: key}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(87 * time.Millisecond)
	}
	typed, open := false, false
	advances := 0
	for step := 1; ; step++ {
		prefix := fmt.Sprintf("%02d-", step)
		t.Log("awaiting manual review", prefix)
		var action string
		for {
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			list, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range list {
				if strings.HasPrefix(f.Name(), prefix) && !strings.HasSuffix(f.Name(), ".png") {
					action = strings.TrimPrefix(f.Name(), prefix)
					break
				}
			}
			if action != "" {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		switch {
		case action == "finish":
			return
		case action == "capture":
		case action == "diagnostics" && !open && !typed:
			send("shift+f10")
			open = true
		case action == "read" && typed && open:
			send("ret")
			typed = false
		case open && !typed && commands[action] != "":
			for _, r := range commands[action] {
				k := map[rune]string{' ': "space", '-': "minus", '/': "slash", '\\': "backslash", ':': "shift+semicolon", '.': "dot", '|': "shift+backslash"}[r]
				if k == "" {
					k = string(r)
				}
				send(k)
			}
			typed = true
		case action == "close-window" && open && !typed:
			send("alt+f4")
			open = false
		case action == "language-next" && advances == 0 && !open && !typed:
			send("alt+n")
			advances++
		case action == "keyboard-next" && advances == 1 && !open && !typed:
			send("alt+n")
			advances++
		default:
			t.Fatal("unsupported review action", action)
		}
		time.Sleep(1600 * time.Millisecond)
		shot, err := Screenshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, prefix+action+".png"), shot, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Validate the complete backing chain and all guest-addressable extents
// before starting this disposable test guest.
func verifyDisposableDisk(t *testing.T, ctx context.Context, s Spec) {
	t.Helper()
	meta, err := inspectVolume(ctx, DiskPath(s))
	if err != nil || meta.Size != 64<<30 || !meta.standalone() || len(meta.Snapshots) != 0 || len(s.Volumes) != 0 {
		t.Fatal("not a disposable 64 GiB guest", err)
	}
	data, err := image(ctx, "map", "--output=json", "-f", "qcow2", DiskPath(s))
	var extents []struct {
		Start, Length int64
		Data, Zero    bool
	}
	if err != nil || json.Unmarshal(data, &extents) != nil {
		t.Fatal("cannot read disk allocation map", err)
	}
	var total int64
	for _, e := range extents {
		if !e.Zero || e.Data || e.Start != total || e.Length <= 0 {
			t.Fatal("nonempty disk")
		}
		total += e.Length
	}
	if total != meta.Size {
		t.Fatal("incomplete allocation map")
	}
	t.Logf("new qcow2, no backing/snapshots, %d logically zero bytes", total)
}

func verifyOnlyTarget(t *testing.T, m *monitor, hasDriver bool) {
	t.Helper()
	var blocks []struct {
		Device   string
		Inserted struct {
			RO    bool
			Drv   string
			Image struct {
				Size int64 `json:"virtual-size"`
			}
		}
	}
	if err := m.execute("query-block", &blocks); err != nil {
		t.Fatal(err)
	}
	roots, discs := 0, 0
	for _, disk := range blocks {
		t.Logf("%s: %s, bytes=%d RO=%t", disk.Device, disk.Inserted.Drv, disk.Inserted.Image.Size, disk.Inserted.RO)
		switch disk.Device {
		case "root":
			if disk.Inserted.RO || disk.Inserted.Drv != "qcow2" || disk.Inserted.Image.Size != 64<<30 {
				t.Fatal("unexpected root")
			}
			roots++
		case "installer", "payload", "drivers":
			if !disk.Inserted.RO {
				t.Fatal("writable removable media")
			}
			discs++
		case "pflash0", "pflash1":
			if disk.Inserted.Drv != "raw" || disk.Inserted.Image.Size > 64<<20 {
				t.Fatal("unexpected firmware")
			}
		default:
			t.Fatal("unexpected storage", disk.Device)
		}
	}
	expect := 2
	if hasDriver {
		expect++
	}
	if roots != 1 || discs != expect {
		t.Fatal("unexpected disk counts", roots, discs)
	}
}
