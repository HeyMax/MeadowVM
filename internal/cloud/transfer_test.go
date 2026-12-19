package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"meadowvm/internal/images"
	"meadowvm/internal/vm"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
)

func transferHost(t *testing.T) *Manager {
	t.Helper()
	// Keep QMP paths short. The state check only sees an absent local socket;
	// no manager watcher, guest, listener, SSH or network request is started.
	root, err := os.MkdirTemp("/tmp", "mv-transfer-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, d := range []string{"images", "backups", "vms"} {
		if err := os.Mkdir(filepath.Join(root, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	img := images.Image{ID: "alpine-3.25.1", Arch: runtime.GOARCH, User: "alpine"}
	return &Manager{dir: root, ctx: ctx, cancel: cancel, items: map[string]*Instance{}, volumes: map[string]Volume{}, catalog: map[string]images.Image{img.ID: img}}
}

func coldTool(t *testing.T, bin string, args ...string) {
	t.Helper()
	if _, e := exec.LookPath(bin); e != nil {
		t.Skipf("offline disk fixture requires %s", bin)
	}
	if b, e := exec.Command(bin, args...).CombinedOutput(); e != nil {
		t.Fatalf("%s: %v: %s", bin, e, b)
	}
}

func coldRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func coldGuest(t *testing.T) (*Manager, *Instance) {
	t.Helper()
	m := transferHost(t)
	v := &Instance{Request: Request{Name: "studio", ImageID: "alpine-3.25.1", CPUs: 1, MemoryMiB: 1024, DiskGiB: 3}, ID: "v-123456789abc", CreatedAt: time.Now().UTC(), Status: "stopped", Network: "nat", Ports: []vm.Port{{Host: 18080, Guest: 80}}, SSHPort: 22022}
	m.items[v.ID] = v
	dir := m.vmDir(v.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"id_ed25519": "directory-private-identity", "id_ed25519.pub": "public-identity", "seed.iso": "setup-seed", "qemu.log": "private log", "console.log": "private serial", "known_hosts": "[127.0.0.1]:22022 ssh-ed25519 AAAATEST\n[127.0.0.1]:22023 ssh-ed25519 STALE\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.save(v); err != nil {
		t.Fatal(err)
	}
	spec := m.spec(*v)
	disk := vm.DiskPath(spec)
	coldTool(t, "qemu-img", "create", "-q", "-f", "qcow2", spec.Base, "256M")
	coldTool(t, "qemu-io", "-f", "qcow2", "-c", "write -P 0x31 0 4k", spec.Base)
	img := m.catalog[v.ImageID]
	content := coldRead(t, spec.Base)
	img.Size = int64(len(content))
	img.SHA256 = fmt.Sprintf("%x", sha256.Sum256(content))
	m.catalog[img.ID] = img
	coldTool(t, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", spec.Base, disk, "3G")
	coldTool(t, "qemu-io", "-f", "qcow2", "-c", "write -P 0x41 2G 64k", disk)
	return m, v
}

func coldPort() (int, error) { return 22023, nil }
func assertNoTransferFiles(t *testing.T, m *Manager) {
	t.Helper()
	for _, parent := range []string{m.vmDir(""), m.backupDir("")} {
		entries, e := os.ReadDir(parent)
		if e != nil {
			t.Fatal(e)
		}
		for _, entry := range entries {
			if parent != m.vmDir("") || m.items[entry.Name()] == nil {
				t.Fatalf("temporary or orphaned data: %s", entry.Name())
			}
		}
	}
}

func TestTransferGuest(t *testing.T) {
	source, v := coldGuest(t)
	ctx := context.Background()
	before := *v
	original := coldRead(t, vm.DiskPath(source.spec(*v)))
	var wire bytes.Buffer
	checked, err := source.CheckExport(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed := checked
	changed.epoch++
	if e := source.ExportExpectedGuest(ctx, changed, &wire); e == nil || wire.Len() != 0 {
		t.Fatal("stale source accepted")
	}
	if err := source.ExportExpectedGuest(ctx, checked, &wire); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*v, before) || !bytes.Equal(original, coldRead(t, vm.DiskPath(source.spec(*v)))) {
		t.Fatal("source changed")
	}
	assertNoTransferFiles(t, source)
	if wire.Len() > 2<<20 || bytes.Contains(wire.Bytes(), []byte("private log")) || bytes.Contains(wire.Bytes(), []byte(source.dir)) {
		t.Fatal("unexpected archive content")
	}
	dst := transferHost(t)
	dst.catalog[v.ImageID] = source.catalog[v.ImageID]
	if _, e := dst.ImportExpectedGuest(ctx, bytes.NewReader(wire.Bytes()), "v-123456789abd", dst.catalog[v.ImageID].SHA256); e == nil {
		t.Fatal("wrong expected id")
	}
	if _, e := dst.ImportExpectedGuest(ctx, bytes.NewReader(wire.Bytes()), v.ID, fmt.Sprintf("%064d", 1)); e == nil {
		t.Fatal("wrong image pin")
	}
	allocate := 0
	got, e := dst.importGuest(ctx, bytes.NewReader(wire.Bytes()), func() (int, error) {
		allocate++
		if allocate == 1 {
			return v.SSHPort, nil
		}
		return coldPort()
	}, v.ID, dst.catalog[v.ImageID].SHA256)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != "stopped" || got.Network != "isolated" || len(got.Ports) != 0 || got.SSHPort != 22023 || got.ID != v.ID || got.Request != v.Request || !got.Standalone || !got.CreatedAt.Equal(v.CreatedAt) {
		t.Fatalf("unsafe target state: %+v", got)
	}
	dir := dst.vmDir(got.ID)
	for _, name := range []string{"seed.iso", "id_ed25519", "id_ed25519.pub"} {
		if !bytes.Equal(coldRead(t, filepath.Join(dir, name)), coldRead(t, filepath.Join(source.vmDir(v.ID), name))) {
			t.Fatal(name)
		}
	}
	if s := string(coldRead(t, filepath.Join(dir, "known_hosts"))); s != "[127.0.0.1]:22023 ssh-ed25519 AAAATEST\n" {
		t.Fatal("wrong key relocation")
	}
	for _, name := range []string{"qemu.log", "console.log", "metadata.json", "SHA256SUMS"} {
		if _, e = os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			t.Fatal("unwanted file", name)
		}
	}
	var stored Instance
	if e = json.Unmarshal(coldRead(t, filepath.Join(dir, "instance.json")), &stored); e != nil || !reflect.DeepEqual(stored, got) {
		t.Fatalf("registration differs from disk: %v", e)
	}
	coldTool(t, "qemu-io", "-r", "-f", "qcow2", "-c", "read -P 0x31 0 4k", "-c", "read -P 0x41 2G 64k", vm.DiskPath(dst.spec(got)))
	if _, e = dst.ImportGuest(ctx, bytes.NewReader(wire.Bytes())); e == nil {
		t.Fatal("duplicate accepted")
	}
	if e = dst.ExportGuest(ctx, v.ID, io.Discard); e != nil {
		t.Fatalf("standalone re-export: %v", e)
	}
	assertNoTransferFiles(t, dst)
}

func TestTransferAdmission(t *testing.T) {
	m, v := coldGuest(t)
	original := *v
	for _, bad := range []func(*Instance){
		func(x *Instance) { x.Status = "running" }, func(x *Instance) { x.ISO = true }, func(x *Instance) { x.Windows = true },
		func(x *Instance) { x.MediaAttached = true }, func(x *Instance) { x.PayloadBytes = 1 }, func(x *Instance) { x.Setup = "waiting" },
		func(x *Instance) { x.Error = "uncertain" }, func(x *Instance) { x.ShutdownPending = true }, func(x *Instance) { x.Snapshots = []Snapshot{{Name: "keep"}} },
		func(x *Instance) { x.DiskGiB = 5 }, func(x *Instance) { x.Standalone = true }, func(x *Instance) { x.Network = "other" },
	} {
		*v = original
		bad(v)
		if _, e := m.CheckExport(v.ID); e == nil {
			t.Fatalf("accepted %+v", *v)
		}
	}
	*v = original
	img := m.catalog[v.ImageID]
	img.Deprecated = true
	m.catalog[v.ImageID] = img
	if _, e := m.CheckExport(v.ID); e == nil {
		t.Fatal("deprecated image accepted")
	}
	img.Deprecated = false
	m.catalog[v.ImageID] = img
	m.volumes["d"] = Volume{InstanceID: v.ID}
	if _, e := m.CheckExport(v.ID); e == nil {
		t.Fatal("attached volume")
	}
	delete(m.volumes, "d")
	if _, e := m.CheckExport("../" + v.ID); e == nil {
		t.Fatal("traversal")
	}
	disk := vm.DiskPath(m.spec(*v))
	coldTool(t, "qemu-img", "snapshot", "-c", "hidden", disk)
	if _, e := m.CheckExport(v.ID); e == nil {
		t.Fatal("hidden snapshot")
	}
	coldTool(t, "qemu-img", "snapshot", "-d", "hidden", disk)
	if _, e := m.CheckExport(v.ID); e != nil {
		t.Fatalf("deleted snapshot: %v", e)
	}
}

func TestTransferFailureCleanup(t *testing.T) {
	src, v := coldGuest(t)
	dst := transferHost(t)
	ctx := context.Background()
	var w bytes.Buffer
	if err := src.ExportGuest(ctx, v.ID, &w); err != nil {
		t.Fatal(err)
	}
	data := w.Bytes()
	corrupt := bytes.Clone(data)
	corrupt[len(corrupt)/2] ^= 3
	for _, b := range [][]byte{nil, data[:len(data)-1], data[:len(data)/2], corrupt, append(bytes.Clone(data), 9)} {
		if _, e := dst.importGuest(ctx, bytes.NewReader(b), coldPort, "", ""); e == nil {
			t.Fatal("accepted damaged stream")
		}
		assertNoTransferFiles(t, dst)
	}
	dst.items["conflict"] = &Instance{ID: "conflict", Request: Request{Name: v.Name}}
	if _, e := dst.ImportGuest(ctx, bytes.NewReader(data)); e == nil {
		t.Fatal("same name")
	}
	delete(dst.items, "conflict")
	if _, e := dst.importGuest(ctx, bytes.NewReader(data), func() (int, error) { return v.SSHPort, nil }, "", ""); e == nil {
		t.Fatal("existing port reused")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := dst.ImportGuest(cancelled, bytes.NewReader(data)); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel: %v", e)
	}
	assertNoTransferFiles(t, dst)
	if len(dst.items) != 0 {
		t.Fatal("provisional object survived")
	}
}

type blockedTransfer struct {
	sent   chan struct{}
	resume chan struct{}
}

func (b *blockedTransfer) Write(p []byte) (int, error) {
	close(b.sent)
	<-b.resume
	return 0, io.ErrClosedPipe
}

func TestTransferConcurrency(t *testing.T) {
	src, v := coldGuest(t)
	b := &blockedTransfer{make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- src.ExportGuest(context.Background(), v.ID, b) }()
	select {
	case <-b.sent:
	case e := <-done:
		t.Fatalf("export ended early: %v", e)
	case <-time.After(10 * time.Second):
		t.Fatal("no export")
	}
	if e := src.Action(v.ID, "delete"); e == nil {
		t.Fatal("delete during export")
	}
	if e := src.Configure(v.ID, Config{}); e == nil {
		t.Fatal("edit during export")
	}
	if _, e := src.CheckExport(v.ID); e == nil {
		t.Fatal("second export")
	}
	close(b.resume)
	if e := <-done; !errors.Is(e, io.ErrClosedPipe) {
		t.Fatal(e)
	}
	assertNoTransferFiles(t, src)
	if v.Status != "stopped" {
		t.Fatal("source busy after transfer")
	}
	var wire bytes.Buffer
	if err := src.ExportGuest(context.Background(), v.ID, &wire); err != nil {
		t.Fatal(err)
	}
	dst := transferHost(t)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := dst.importGuest(context.Background(), bytes.NewReader(wire.Bytes()), coldPort, "", "")
			results <- e
		}()
	}
	wg.Wait()
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected exactly one successful import")
	}
	assertNoTransferFiles(t, dst)
}
