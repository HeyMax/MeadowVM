package cloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"meadowvm/internal/images"
)

func TestDropAdmissionAndRecovery(t *testing.T) {
	m := transferHost(t)
	v := &Instance{ID: "v-000000001111", CreatedAt: time.Now().UTC(), Status: "running", Request: Request{Desktop: true, Name: "test", ImageID: "alpine-3.25.1"}}
	m.items[v.ID] = v
	if err := os.Mkdir(m.vmDir(v.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.beginDrop(v.ID, v.CreatedAt.Add(-time.Second), false); !errors.Is(err, errDropState) {
		t.Fatal("stale VM accepted")
	}
	if _, _, err := m.beginDrop(v.ID, v.CreatedAt, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.beginDrop(v.ID, v.CreatedAt, false); err == nil {
		t.Fatal("concurrent transfer")
	}
	if err := m.Action(v.ID, "restart"); err == nil {
		t.Fatal("race with restart")
	}
	m.finishDrop(v, "file-drop", context.Canceled)
	v.DropAttached = true
	v.DropCount = 1
	if _, _, err := m.beginDrop(v.ID, v.CreatedAt, false); err == nil {
		t.Fatal("replaced attached USB")
	}
	if err := os.WriteFile(m.dropPath(v.ID), []byte("read-only"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{".drop-tmp-12345", "build.iso", "system.qcow2"} {
		if err := os.WriteFile(filepath.Join(m.vmDir(v.ID), n), []byte("preserve owned disks"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	v.Status = "stopped"
	m.recoverDrop(v, false)
	if v.DropAttached || v.DropCount != 0 || v.DropBytes != 0 || v.Error != "" {
		t.Fatal(v)
	}
	for _, n := range []string{"drop.img", ".drop-tmp-12345"} {
		if _, e := os.Lstat(filepath.Join(m.vmDir(v.ID), n)); !os.IsNotExist(e) {
			t.Fatal("staging file left behind")
		}
	}
	for _, n := range []string{"build.iso", "system.qcow2"} {
		data, e := os.ReadFile(filepath.Join(m.vmDir(v.ID), n))
		if e != nil || string(data) != "preserve owned disks" {
			t.Fatal("unrelated storage changed")
		}
	}
	if e := m.Drop(context.Background(), v.ID, v.CreatedAt, []images.DropFile{{Name: "../not-a-file"}}, nil); e == nil {
		t.Fatal("invalid manifest")
	}
}
