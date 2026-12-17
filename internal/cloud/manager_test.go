package cloud

import (
	"meadowvm/internal/images"
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveState(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	m, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	if second, err := Open(dir); err == nil {
		second.Close()
		t.Fatal("second writer accepted")
	}
	if len(m.State().Instances) != 0 {
		t.Fatal("unexpected instance")
	}
	m.Close()
	raw := filepath.Join(dir, "vms", "v-abcdefabcdef")
	if e = os.Mkdir(raw, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(raw, "instance.json"), []byte("{\"id\":\"../not-a-vm\"}"), 0600); e != nil {
		t.Fatal(e)
	}
	if other, err := Open(dir); err == nil {
		other.Close()
		t.Fatal("read inconsistent data")
	}
	if _, e = os.Stat(raw); e != nil {
		t.Fatal("corrupt instance was removed")
	}
}
func TestPrivateStorage(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0755)
	if e := Prepare(dir); e == nil {
		t.Error("world-readable home accepted")
	}
	link := filepath.Join(t.TempDir(), "data")
	if e := os.Symlink(t.TempDir(), link); e != nil {
		t.Fatal(e)
	}
	if e := Prepare(link); e == nil {
		t.Fatal("symlink home accepted")
	}
}
func TestAdmission(t *testing.T) {
	if len(images.Catalog()) == 0 {
		t.Skip("unsupported host")
	}
	img := images.Catalog()[0]
	m := Manager{dir: t.TempDir(), host: Host{CPUs: 4, MemoryMiB: 4096}, catalog: map[string]images.Image{img.ID: img}, items: map[string]*Instance{}}
	req := Request{Name: "hello", ImageID: img.ID, CPUs: 1, MemoryMiB: 2048, DiskGiB: 4}
	if err := m.validate(req); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"", "/host", "../x", "foo;true", "无效", "Host", "x-", "hello\nworld"} {
		r := req
		r.Name = n
		if m.validate(r) == nil {
			t.Errorf("invalid %q", n)
		}
	}
	m.items["one"] = &Instance{ID: "one", Request: req, Status: "creating"}
	if m.admit(req, "") == nil {
		t.Fatal("memory reservation ignored")
	}
	bad := req
	bad.ImageID = "../../other"
	if m.validate(bad) == nil {
		t.Fatal("arbitrary image")
	}
}
func TestSnapshotMerge(t *testing.T) {
	out := merge([]Snapshot{{ID: "s-1", Name: "old"}, {ID: "s-2", Name: "keep"}}, []string{"s-2", "s-3"})
	if len(out) != 2 || out[0].Name != "keep" || out[1].Name != "s-3" {
		t.Fatal(out)
	}
}
