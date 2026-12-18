package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureConnector exercises enrollment without opening sockets or reading SSH keys.
type fixtureConnector struct {
	node   string
	before func()
}

func (f *fixtureConnector) Inspect(ctx context.Context, target Target, open bool) (NodeReply, error) {
	if _, ok := ctx.Deadline(); !ok {
		return NodeReply{}, errors.New("missing timeout")
	}
	if f.before != nil {
		f.before()
	}
	r := NodeReply{Protocol: Protocol, NodeID: f.node, Inventory: Inventory{Version: "test", Instances: []Guest{{ID: "v-aabbccddeeff", Name: "demo", Status: "running", Desktop: true}}}}
	if open {
		r.Port = 17942
		r.Ticket = strings.Repeat("f", 64)
	}
	return r, nil
}
func (*fixtureConnector) Dial(context.Context, Target, int) (net.Conn, error) {
	panic("unexpected dial")
}
func fixtureTarget() Target {
	return Target{Label: "测试机", Address: "worker.example", User: "tester", Port: 22}
}
func TestFleetRegistration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c := &fixtureConnector{node: token()}
	r, e := New(dir, c)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	target := fixtureTarget()
	h, e := r.Add(ctx, target)
	if e != nil || !h.Online || len(h.Instances) != 1 {
		t.Fatal(h, e)
	}
	copyTarget := Target{Label: "alias", User: target.User, Address: "alias.example", Port: 22}
	if _, e := r.Add(ctx, copyTarget); e == nil {
		t.Fatal("duplicate identity")
	}
	c.node = r.self
	if _, e := r.Add(ctx, copyTarget); e == nil {
		t.Fatal("accepted self")
	}
	c.node = r.hosts[h.ID].NodeID
	data, e := os.ReadFile(filepath.Join(dir, "hosts.json"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(data), "demo") || strings.Contains(string(data), "ticket") {
		t.Fatal("inventory or credentials persisted")
	}
	snapshot, e := json.Marshal(r.List())
	if e != nil || strings.Contains(string(snapshot), c.node) {
		t.Fatal("peer identity leaked")
	}
	r.Close()
	other, e := New(dir, c)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	restored := other.List()
	if other.self != r.self || len(restored) != 1 || restored[0].ID != h.ID || restored[0].Online || restored[0].CheckedAt != nil {
		t.Fatal("unsafe restart state")
	}
	if x, e := other.Refresh(ctx, h.ID); e != nil || !x.Online {
		t.Fatal(x, e)
	}
	c.node = token()
	if _, e := other.Open(ctx, h.ID, ""); !errors.Is(e, ErrIdentity) {
		t.Fatal("did not pin identity", e)
	}
	if bad := other.List()[0]; bad.Online || len(bad.Instances) > 0 || bad.Error == "" {
		t.Fatal("stale guest data")
	}
	if e := other.Remove(h.ID); e != nil || len(other.List()) != 0 {
		t.Fatal(e)
	}
	if _, e := other.Refresh(ctx, h.ID); !errors.Is(e, ErrUnknown) {
		t.Fatal(e)
	}
}
func TestFleetRemoveDuringRefresh(t *testing.T) {
	ctx := context.Background()
	c := &fixtureConnector{node: token()}
	r, e := New(t.TempDir(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h, e := r.Add(ctx, fixtureTarget())
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	c.before = func() { close(entered); <-release }
	done := make(chan error, 1)
	go func() { _, e := r.Refresh(ctx, h.ID); done <- e }()
	<-entered
	err := r.Remove(h.ID)
	close(release)
	if e := <-done; err != nil || !errors.Is(e, ErrUnknown) || len(r.List()) != 0 {
		t.Fatal(err, e)
	}
}
func TestFleetUntrustedRecords(t *testing.T) {
	for _, v := range []string{"[", "null", "[{}]"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "hosts.json")
		if e := os.WriteFile(path, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := New(dir, &fixtureConnector{}); e == nil {
			t.Fatalf("accepted %q", v)
		}
		if got, e := os.ReadFile(path); e != nil || string(got) != v {
			t.Fatal("corruption was overwritten")
		}
	}
	dir := t.TempDir()
	if e := os.Symlink("missing", filepath.Join(dir, "node.id")); e != nil {
		t.Fatal(e)
	}
	if _, e := New(dir, &fixtureConnector{}); e == nil {
		t.Fatal("followed symlink")
	}
}
func TestFleetSSHInputs(t *testing.T) {
	t.Setenv("MEADOWVM_KNOWN_HOSTS", "")
	t.Setenv("MEADOWVM_SSH_IDENTITY", "")
	for _, s := range []string{"", "-p", "-oProxyCommand=echo", "foo@example.org", "a/host", "host:2222", "0.0.0.0", "::", "bad\nname", "a b"} {
		x := fixtureTarget()
		x.Address = s
		if _, e := sshArgs(x); e == nil {
			t.Fatal("invalid target", s)
		}
	}
	for _, s := range []string{"root", "ROOT", "-bad", "user@host", "a b"} {
		x := fixtureTarget()
		x.User = s
		if _, e := sshArgs(x); e == nil {
			t.Fatal("invalid user", s)
		}
	}
	args, e := sshArgs(fixtureTarget())
	if e != nil {
		t.Fatal(e)
	}
	for _, flag := range []string{"-F /dev/null", "StrictHostKeyChecking=yes", "BatchMode=yes", "ForwardAgent=no", "ForwardX11=no"} {
		if !strings.Contains(strings.Join(args, " "), flag) {
			t.Fatal(flag)
		}
	}
}
