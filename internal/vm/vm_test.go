package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testSpec(t *testing.T) Spec {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "guest")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return Spec{ID: "v-1234abcdef23", Dir: dir, Base: filepath.Join(dir, "base.qcow2"), Seed: filepath.Join(dir, "init.iso"), CPUs: 1, MemoryMiB: 512, DiskGiB: 1, SSHPort: 21222}
}

func TestLaunchIsolation(t *testing.T) {
	s := testSpec(t)
	s.Seed = filepath.Join(s.Dir, "a,bootindex=2.iso")
	args := strings.Join((host{accel: "tcg"}).args(s, "qmp.sock"), " ")
	for _, expected := range []string{"-display none", "-monitor none", "-no-user-config", "-nodefaults", "restrict=on,hostfwd=tcp:127.0.0.1:21222-:22", "a,,bootindex=2.iso,format=raw,readonly=on", "-accel tcg", "virtio-blk-pci,drive=root,bootindex=1", "-qmp unix:"} {
		if !strings.Contains(args, expected) {
			t.Fatalf("missing %s in %s", expected, args)
		}
	}
	for _, unexpected := range []string{"-virtfs", "-vnc", "-incoming", "-fsdev", "script="} {
		if strings.Contains(args, unexpected) {
			t.Fatalf("unexpected %s", unexpected)
		}
	}
}

func TestLockedDiskAndUnknownState(t *testing.T) {
	s := testSpec(t)
	if running, err := State(s); err != nil || running {
		t.Fatalf("empty state %t %v", running, err)
	}
	f, err := lease(s)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = State(s); !errors.Is(err, errBusy) {
		t.Fatalf("lock holder not protected: %v", err)
	}
	if err = Snapshot(context.Background(), s, "create", "guest-1"); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	if err = Stop(context.Background(), s, true); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
}

func TestUntrustedPathsAndInvalidSnapshots(t *testing.T) {
	s := testSpec(t)
	for _, id := range []string{"", ".bad", "-f", "ok,foo=bar", "../../unrelated", "a b", strings.Repeat("1", 129)} {
		if Snapshot(context.Background(), s, "create", id) == nil {
			t.Fatal(id)
		}
	}
	if err := os.Chmod(s.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := lease(s); err == nil {
		t.Fatal("accepted shared VM directory")
	}
	if err := os.Chmod(s.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.Seed, filepath.Join(s.Dir, "qemu.log")); err != nil {
		t.Fatal(err)
	}
	if _, err := lease(s); err == nil {
		t.Fatal("followed a symlink")
	}
	if _, err := os.Stat(s.Seed); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestQMPForeignIdentity(t *testing.T) {
	s := testSpec(t)
	client, c := net.Pipe()
	done := make(chan error, 1)
	go func() {
		var e error
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second * 2))
		fmt.Fprintln(c, "{\"QMP\":{}}")
		requests := json.NewDecoder(c)
		var req struct{ Execute string }
		for _, cmd := range []string{"qmp_capabilities", "query-uuid"} {
			if e = requests.Decode(&req); e != nil || req.Execute != cmd {
				done <- fmt.Errorf("unexpected request: %+v %v", req, e)
				return
			}
			fmt.Fprintln(c, "{\"event\":\"RESET\"}")
			fmt.Fprintln(c, "{\"return\":{\"UUID\":\"another-instance\"}}")
		}
		if requests.Decode(&req) == nil {
			done <- fmt.Errorf("unexpected destructive command %s", req.Execute)
			return
		}
		done <- nil
	}()
	_, err := handshake(context.Background(), client, s)
	if err == nil || !strings.Contains(err.Error(), "身份") {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestQEMUIntegration(t *testing.T) {
	if os.Getenv("MEADOWVM_QEMU_TEST") != "1" {
		t.Skip("set MEADOWVM_QEMU_TEST=1 for real QEMU")
	}
	t.Run("default", testLifecycle)
	t.Run("software", func(t *testing.T) {
		t.Setenv("MEADOWVM_ACCEL", "tcg")
		testLifecycle(t)
	})
}

func testLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := testSpec(t)
	accel, err := Check()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("accelerator", accel)
	addr, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SSHPort = addr.Addr().(*net.TCPAddr).Port
	addr.Close()
	if err = os.WriteFile(s.Seed, make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if e, err := image(ctx, "create", "-f", "qcow2", s.Base, "32M"); err != nil {
		t.Fatal(err, string(e))
	}
	if err = CreateDisk(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err = CreateDisk(ctx, s); !errors.Is(err, os.ErrExist) {
		t.Fatal("duplicate create", err)
	}
	if err = Snapshot(ctx, s, "create", "checkpoint-1"); err != nil {
		t.Fatal(err)
	}
	if err = Snapshot(ctx, s, "create", "checkpoint-1"); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		v := Volume{ID: fmt.Sprintf("d-test-%d", i), Path: filepath.Join(s.Dir, fmt.Sprintf("data,vol%d.qcow2", i))}
		if err := NewVolume(ctx, v.Path, 1); err != nil {
			t.Fatal(err)
		}
		if err := NewVolume(ctx, v.Path, 1); !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		s.Volumes = append(s.Volumes, v)
	}
	if err = GrowVolume(ctx, DiskPath(s), 4); err == nil {
		t.Fatal("grow accepted a system overlay")
	}
	if err = Start(ctx, s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Stop(context.Background(), s, true); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	if ok, err := State(s); !ok || err != nil {
		t.Fatal("state", ok, err)
	}
	if err = Start(ctx, s); !errors.Is(err, errBusy) {
		t.Fatal("duplicate start", err)
	}
	if err = Snapshot(ctx, s, "restore", "checkpoint-1"); !errors.Is(err, errBusy) {
		t.Fatal("online revert allowed", err)
	}
	if err = GrowVolume(ctx, s.Volumes[0].Path, 2); err == nil {
		t.Fatal("online grow allowed")
	}
	list, err := Snapshots(ctx, s)
	if err != nil || len(list) != 1 || list[0] != "checkpoint-1" {
		t.Fatal(list, err)
	}
	if l, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", s.SSHPort), time.Second); err != nil {
		t.Fatal(err)
	} else {
		l.Close()
	}
	if err = Stop(ctx, s, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := State(s); ok || err != nil {
		t.Fatal("still active", ok, err)
	}
	if err = Snapshot(ctx, s, "restore", "checkpoint-1"); err != nil {
		t.Fatal(err)
	}
	if err = Snapshot(ctx, s, "delete", "checkpoint-1"); err != nil {
		t.Fatal(err)
	}
	if err = Snapshot(ctx, s, "restore", "checkpoint-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = GrowVolume(ctx, s.Volumes[0].Path, 2); err != nil {
		t.Fatal(err)
	}
	if err = GrowVolume(ctx, s.Volumes[0].Path, 1); err == nil {
		t.Fatal("shrink allowed")
	}
	s.Volumes = s.Volumes[1:]
	// A replacement manager can recover the VM after the launching process exits.
	env, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDetachedStart$")
	child.Env = append(os.Environ(), "MEADOWVM_TEST_VM="+string(env))
	if data, err := child.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	if !Running(s) {
		t.Fatal("VM was not reattached")
	}
	if err = Stop(ctx, s, true); err != nil {
		t.Fatal(err)
	}
}

func TestDetachedStart(t *testing.T) {
	input := os.Getenv("MEADOWVM_TEST_VM")
	if input == "" || os.Getenv("MEADOWVM_QEMU_TEST") != "1" {
		t.Skip("integration helper")
	}
	var s Spec
	if err := json.Unmarshal([]byte(input), &s); err != nil {
		t.Fatal(err)
	}
	if err := Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeSafety(t *testing.T) {
	ctx := context.Background()
	s := testSpec(t)
	for _, v := range []Volume{{ID: "d-1", Path: DiskPath(s)}, {ID: "d-1", Path: s.Base}, {ID: "bad,id", Path: "file.qcow2"}, {ID: "d-1", Path: "file.qcow2"}} {
		s.Volumes = []Volume{v}
		if err := checkVolumes(ctx, s); err == nil {
			t.Fatal(v)
		}
	}
	s.Volumes = make([]Volume, 5)
	if err := checkVolumes(ctx, s); err == nil {
		t.Fatal("accepted too many disks")
	}
	path := filepath.Join(s.Dir, "alias.qcow2")
	if err := os.Symlink(s.Base, path); err != nil {
		t.Fatal(err)
	}
	if err := NewVolume(ctx, path, 1); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote symlink", err)
	}
	if err := GrowVolume(ctx, path, 1); err == nil {
		t.Fatal("followed symlink")
	}
	if err := NewVolume(ctx, "relative.qcow2", 1); err == nil {
		t.Fatal("relative accepted")
	}
	if err := NewVolume(ctx, filepath.Join(s.Dir, "invalid.qcow2"), 0); err == nil {
		t.Fatal("zero size")
	}
}
