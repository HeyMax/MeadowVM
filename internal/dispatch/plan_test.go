package dispatch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
)

func fixtureHost(id string) fleet.Host {
	return fleet.Host{ID: id, Online: true, Target: fleet.Target{Label: id}, Inventory: fleet.Inventory{Dispatch: 1, Arch: "amd64", CPUs: 4, MemoryMiB: 8192, FreeDiskGiB: 12, Accelerator: "kvm", Images: []fleet.BaseImage{{ID: "linux", SHA256: strings.Repeat("a", 64), Status: "ready", MinDiskGiB: 2, MinMemoryMiB: 512}}}}
}
func TestDispatchRanking(t *testing.T) {
	a, b := fixtureHost("local"), fixtureHost("peer")
	p := Plan{Kind: "create", task: Task{Request: &cloud.Request{ImageID: "linux", Name: "build", CPUs: 2, DiskGiB: 8, MemoryMiB: 2048}}}
	rank := func(a, b fleet.Host) string {
		q := p
		q.Candidates = []Candidate{q.assess(a, b), q.assess(a, a)}
		q.rank()
		return q.Recommended
	}
	if rank(a, b) != "local" {
		t.Fatal("prefer local on exact tie")
	}
	a.Instances = []fleet.Guest{{ID: "used", Name: "busy", MemoryMiB: 1024, CPUs: 1, Status: "running"}}
	if rank(a, b) != "peer" {
		t.Fatal("prefer capacity")
	}
	b.Images[0].Status = "missing"
	if rank(a, b) != "local" {
		t.Fatal("prefer verified cache")
	}
	a.Accelerator = "tcg"
	if rank(a, b) != "peer" {
		t.Fatal("prefer native accelerator")
	}
	b.Instances = []fleet.Guest{{Name: "build", ID: "other", Status: "stopped"}}
	if rank(a, b) != "local" {
		t.Fatal("name collision")
	}
	for _, change := range []func(*fleet.Host){
		func(h *fleet.Host) { h.Online = false },
		func(h *fleet.Host) { h.Unavailable = true },
		func(h *fleet.Host) { h.Dispatch = 0 },
		func(h *fleet.Host) { h.Images = nil },
		func(h *fleet.Host) { h.Images[0].Status = "error" },
		func(h *fleet.Host) { h.FreeDiskGiB = 1 },
		func(h *fleet.Host) { h.MemoryMiB = 2048 },
		func(h *fleet.Host) { h.Instances = []fleet.Guest{{ID: "running", CPUs: 7, Status: "starting"}} },
	} {
		worker := fixtureHost("worker")
		change(&worker)
		if p.assess(a, worker).Eligible {
			t.Fatal(worker)
		}
	}
}
func TestDispatchTransferScope(t *testing.T) {
	src, dst := fixtureHost("local"), fixtureHost("peer")
	for _, kind := range []string{"migrate", "image"} {
		p := Plan{Kind: kind, task: Task{Kind: kind, ImageID: "linux"}, source: cloud.Instance{Request: cloud.Request{ImageID: "linux", Name: "private-name"}}}
		dst = fixtureHost("peer")
		if !p.assess(src, dst).Eligible {
			t.Fatal(kind)
		}
		dst.Arch = "arm64"
		if p.assess(src, dst).Eligible {
			t.Fatal("cross-architecture transfer")
		}
		dst.Arch = src.Arch
		dst.Images[0].SHA256 = strings.Repeat("b", 64)
		if p.assess(src, dst).Eligible {
			t.Fatal("digest mismatch")
		}
		p.Candidates = []Candidate{p.assess(src, dst)}
		raw, err := json.Marshal(p)
		if err != nil || strings.Contains(string(raw), "private-name") || strings.Contains(string(raw), dst.Images[0].SHA256) {
			t.Fatal("internal data in preview")
		}
	}
}
func TestDispatchConfirmationGuards(t *testing.T) {
	s := New(nil, nil)
	defer s.Close()
	s.plans["plan"] = Plan{owner: "mine", ExpiresAt: time.Now().Add(time.Minute), Candidates: []Candidate{{HostID: "worker", Eligible: true}, {HostID: "blocked"}}}
	for _, tc := range []struct{ owner, host string }{{"other", "worker"}, {"mine", "unlisted"}, {"mine", "blocked"}} {
		if _, err := s.Confirm(tc.owner, "plan", tc.host); err == nil {
			t.Fatal(tc)
		}
	}
	if len(s.plans) != 1 || len(s.jobs) > 0 {
		t.Fatal("invalid attempt consumed preview")
	}
	s.jobs["j"] = &Job{owner: "other", HostID: "worker", Status: "running"}
	if _, err := s.Confirm("mine", "plan", "worker"); err == nil || len(s.Jobs("mine")) > 0 {
		t.Fatal("busy target or foreign job")
	}
	s.plans["plan"] = Plan{owner: "mine", ExpiresAt: time.Now().Add(-time.Second)}
	if _, err := s.Confirm("mine", "plan", "worker"); err == nil || len(s.plans) != 0 {
		t.Fatal("expired plan")
	}
	for _, body := range []string{"", "{}", "[]\n", "{}{}\n", strings.Repeat("x", 8193) + "\n", `{"unknown":true}` + "\n"} {
		if _, err := Receive(context.Background(), nil, strings.NewReader(body)); err == nil {
			t.Fatal("bad header")
		}
	}
}
