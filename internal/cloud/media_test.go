package cloud

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testManager(t *testing.T) *Manager {
	t.Helper()
	m, e := Open(filepath.Join(t.TempDir(), "meadow"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(m.Close)
	return m
}
func TestInstaller(t *testing.T) {
	m := testManager(t)
	ctx := context.Background()
	buf := make([]byte, 96<<10)
	apply := func(name string) (Media, error) {
		return m.Import(ctx, name, true, int64(len(buf)), bytes.NewReader(buf))
	}
	if _, e := apply("game.iso"); e == nil {
		t.Fatal("accepted junk")
	}
	copy(buf[16*2048+1:], "CD001")
	for _, name := range []string{"../host.iso", "x.vhd", "c:\\windows.iso", "/test.iso", "a\r.iso"} {
		if _, e := apply(name); e == nil {
			t.Fatal(name)
		}
	}
	other := "BOOTX64.EFI"
	if runtime.GOARCH == "amd64" {
		other = "BOOTAA64.EFI"
	}
	copy(buf[53400:], other)
	if _, e := apply("other.iso"); e == nil {
		t.Fatal("wrong arch")
	}
	clear(buf[53400:])
	item, err := apply("中文 安装.iso")
	if err != nil {
		t.Fatal(err)
	}
	if _, e := apply("duplicate.iso"); e == nil {
		t.Fatal("duplicate")
	}
	id := "v-000000000001"
	v := &Instance{ID: id, Status: "stopped", Request: Request{Desktop: true, ImageID: item.ID}, Windows: true, ISO: true, MediaAttached: true}
	m.mu.Lock()
	m.items[id] = v
	m.mu.Unlock()
	if m.DeleteMedia(item.ID) == nil {
		t.Fatal("removed mounted ISO")
	}
	if m.Snapshot(id, "create", "backup") == nil || m.Backup(id, "cold") == nil {
		t.Fatal("TPM state omitted")
	}
	if e := os.Mkdir(m.vmDir(id), 0700); e != nil {
		t.Fatal(e)
	}
	if e := m.Eject(id); e != nil {
		t.Fatal(e)
	}
	if m.spec(*v).ISO != "" || m.spec(*v).Seed != "" {
		t.Fatal("still attached")
	}
	if e := m.DeleteMedia(item.ID); e != nil {
		t.Fatal(e)
	}
}
func TestPayload(t *testing.T) {
	m := testManager(t)
	id := "v-abc123abcd00"
	v := &Instance{ID: id, Status: "stopped", Request: Request{Desktop: true}}
	if e := os.Mkdir(m.vmDir(id), 0700); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	m.items[id] = v
	m.mu.Unlock()
	trial := func(name string) error {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		f.Write([]byte("MEADOW-BUILD-OK"))
		z.Close()
		return m.Payload(context.Background(), id, int64(b.Len()), &b)
	}
	for _, bad := range []string{"../secret", "D:\\Documents", "pkg/../../hello", "/abs", "..\\folder"} {
		if trial(bad) == nil {
			t.Fatal(bad)
		}
	}
	if e := trial("Game/test.pck"); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(m.buildPath(id))
	if e != nil || !strings.Contains(string(b), "BUILD.ZIP;1") || len(b)%2048 != 0 {
		t.Fatal("invalid CD", e)
	}
	if trial("replacement") == nil {
		t.Fatal("replaced without consent")
	}
	if e = m.Payload(context.Background(), id, 0, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(m.buildPath(id)); !os.IsNotExist(e) {
		t.Fatal("stale payload")
	}
}

func TestWindowsNetworkAndDriverMedia(t *testing.T) {
	m := testManager(t)
	buf := make([]byte, 96<<10)
	copy(buf[16*2048+1:], "CD001")
	installer, e := m.Import(context.Background(), "system.iso", true, int64(len(buf)), bytes.NewReader(buf))
	if e != nil {
		t.Fatal(e)
	}
	buf[1234] = 1
	drivers, e := m.Import(context.Background(), "network.iso", false, int64(len(buf)), bytes.NewReader(buf))
	if e != nil {
		t.Fatal(e)
	}
	id := "v-a00101010101"
	v := &Instance{ID: id, ISO: true, Windows: true, MediaAttached: true, Status: "stopped", Network: "isolated", Request: Request{Name: "test-windows", Desktop: true, CPUs: 2, MemoryMiB: 4096, DiskGiB: 64, ImageID: installer.ID}}
	if e := os.Mkdir(m.vmDir(id), 0700); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	m.items[id] = v
	m.mu.Unlock()
	nic, disc := "virtio", drivers.ID
	c := Config{CPUs: 2, MemoryMiB: 4096, Network: "isolated", WindowsNIC: &nic, DriverImageID: &disc}
	if err := m.Configure(id, c); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteMedia(disc); err == nil {
		t.Fatal("deleted active driver disc")
	}
	spec := m.spec(*v)
	if spec.WindowsNIC != "virtio" || spec.DriverISO != m.mediaPath(drivers.ID) || spec.ISO != m.mediaPath(installer.ID) {
		t.Fatal("wrong drive selection")
	}
	if err := m.verifyMedia(disc, spec.DriverISO); err != nil {
		t.Fatal(err)
	}
	if e := os.Chmod(spec.DriverISO, 0600); e != nil {
		t.Fatal(e)
	}
	buf[1234] = 3
	if err := os.WriteFile(spec.DriverISO, buf, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.verifyMedia(disc, spec.DriverISO); err == nil {
		t.Fatal("tampered driver disc accepted")
	}
	for _, bad := range []string{installer.ID, "../../data", "iso-0000000000000000"} {
		disc = bad
		if err := m.Configure(id, c); err == nil {
			t.Fatal(bad)
		}
	}
	disc = ""
	nic = "arbitrary"
	if err := m.Configure(id, c); err == nil {
		t.Fatal("arbitrary device type")
	}
	if v.DriverImageID != drivers.ID || v.WindowsNIC != "virtio" {
		t.Fatal("failed changes persisted")
	}
	nic = "e1000e"
	if err := m.Configure(id, c); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteMedia(drivers.ID); err != nil {
		t.Fatal(err)
	}
	if v.Network != "isolated" || v.DriverImageID != "" || !v.MediaAttached {
		t.Fatal("unexpected state")
	}
}
