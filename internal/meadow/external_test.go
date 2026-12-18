package meadow

import (
	"meadowvm/internal/cloud"
	"strings"
	"testing"
)

func TestExternalProposal(t *testing.T) {
	a, h := newLab(t)
	for _, im := range h.state.Images {
		r, err := a.Propose("lab", ExternalRequest{Action: "create", Name: "bench", ImageID: im.ID})
		if err != nil || r.Plan == nil {
			t.Fatal(im, err)
		}
		if a.conversations[r.Conversation].pending.request.ImageID != im.ID {
			t.Fatal("substituted requested version")
		}
		if _, err = a.Decision("lab", Decision{Conversation: r.Conversation, PlanID: r.Plan.ID}, false); err != nil {
			t.Fatal(err)
		}
	}
	v := cloud.Instance{ID: "v-123456789abc", Status: "running", Request: cloud.Request{Name: "vm-one", CPUs: 1, MemoryMiB: 1024, ImageID: h.state.Images[0].ID}}
	h.state.Instances = []cloud.Instance{v}
	for _, i := range []ExternalRequest{
		{Action: "delete", InstanceID: v.ID}, {Action: "start", InstanceID: "missing"}, {Action: "stop"}, {Action: "create", ImageID: "unknown", Name: "bench"},
		{Action: "create", ImageID: h.state.Images[1].ID, Name: "bench", Workstation: true}, {Action: "resize", InstanceID: v.ID, Disk: 22},
		{Action: "backup", InstanceID: v.ID, Name: "../../test"}, {Action: "snapshot", InstanceID: v.ID, Name: "bad\nlabel"},
	} {
		if _, err := a.Propose("lab", i); err == nil {
			t.Fatal(i)
		}
	}
	r, err := a.Propose("lab", ExternalRequest{Action: "resize", InstanceID: v.ID, CPUs: 2})
	if err != nil || r.Plan == nil || !strings.Contains(strings.Join(r.Plan.Details, " "), "关机") {
		t.Fatal(err, r)
	}
	h.state.Instances[0].CPUs = 4
	if _, err = a.Decision("lab", Decision{Conversation: r.Conversation, PlanID: r.Plan.ID}, true); err == nil {
		t.Fatal("stale plan")
	}
	if h.count != 0 {
		t.Fatal("proposing made changes")
	}
}

func TestAgentWindowsMediaPin(t *testing.T) {
	a, h := newLab(t)
	h.state.Media = []cloud.Media{
		{ID: "iso-1111111111111111", Arch: "arm64", Windows: true, Name: "one.iso"},
		{ID: "iso-2222222222222222", Arch: "arm64", Windows: true, Name: "two.iso"},
	}
	x := ExternalRequest{Action: "create", Name: "win-test", ImageID: h.state.Media[1].ID}
	r, err := a.Propose("win", x)
	if err != nil || r.Plan == nil || r.Plan.Details[0] != "two.iso" {
		t.Fatal(err, r)
	}
	h.state.Media = h.state.Media[:1]
	if _, err = a.Decision("win", Decision{r.Conversation, r.Plan.ID}, true); err == nil {
		t.Fatal("media silently changed")
	}
	if _, err = a.Propose("win", x); err == nil {
		t.Fatal("missing media")
	}
	x.ImageID = h.state.Media[0].ID
	h.state.Host.SecureBootProblem = "missing"
	if _, err = a.Propose("win", x); err == nil {
		t.Fatal("missing firmware")
	}
	if h.count > 0 {
		t.Fatal("side effect")
	}
}
