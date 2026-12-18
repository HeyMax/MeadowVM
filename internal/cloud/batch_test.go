package cloud

import (
	"context"
	"testing"
	"time"
)

func TestBatchChangeFence(t *testing.T) {
	v := Instance{ID: "v-123456789abc", CreatedAt: time.Now(), Status: "running", Network: "isolated", Request: Request{Name: "one", CPUs: 1}}
	m := &Manager{ctx: context.Background(), items: map[string]*Instance{v.ID: &v}}
	for _, edit := range []func(*Instance){
		func(p *Instance) { p.epoch++ }, func(p *Instance) { p.Status = "stopped" }, func(p *Instance) { p.Network = "nat" },
		func(p *Instance) { p.Name = "changed" }, func(p *Instance) { p.Setup = "installing" }, func(p *Instance) { p.ShutdownPending = true },
		func(p *Instance) { p.MediaAttached = true }, func(p *Instance) { p.CreatedAt = time.Now().Add(time.Minute) }, func(p *Instance) { p.WindowsNIC = "virtio" },
	} {
		old := v
		edit(&old)
		if _, e := m.StartBatchItem(old, "stop"); e != ErrBatchChanged {
			t.Fatal("expected stale preview rejection", e)
		}
	}
	for _, op := range []string{"delete", "stop-setup", "force-stop"} {
		if _, e := m.StartBatchItem(v, op); e != ErrBatchChanged {
			t.Fatal("unsafe batch action")
		}
	}
}
