package vm

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"meadowvm/internal/images"
)

// Opt-in real guest acceptance. Supply the directory containing an already
// downloaded, trusted MeadowVM catalog image. No network download is made.
func TestAlpineGuest(t *testing.T) {
	dir := os.Getenv("MEADOWVM_VM_IMAGE_DIR")
	if dir == "" {
		t.Skip("set MEADOWVM_VM_IMAGE_DIR to an existing image cache")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	img := images.Catalog()[0]
	s := testSpec(t)
	s.Desktop = os.Getenv("MEADOWVM_VM_DESKTOP") == "1"
	s.MemoryMiB = 1024
	s.DiskGiB = 2
	s.Base = images.Path(dir, img)
	base, err := os.Open(s.Base)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, err = io.Copy(digest, base)
	base.Close()
	if err != nil || fmt.Sprintf("%x", digest.Sum(nil)) != img.SHA256 {
		t.Fatal("invalid catalog image")
	}
	address, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SSHPort = address.Addr().(*net.TCPAddr).Port
	extra, err := net.Listen("tcp4", "127.0.0.1:0")
	address.Close()
	if err != nil {
		t.Fatal(err)
	}
	s.Ports = []Port{{Host: extra.Addr().(*net.TCPAddr).Port, Guest: 22}}
	extra.Close()

	key := filepath.Join(s.Dir, "key")
	if output, err := exec.CommandContext(ctx, "ssh-keygen", "-t", "ed25519", "-q", "-f", key, "-N", "", "-C", "meadowvm-test").CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if err = images.Seed(s.Seed, s.ID, "meadowvm-test", img.User, strings.TrimSpace(string(public))); err != nil {
		t.Fatal(err)
	}
	if err = CreateDisk(ctx, s); err != nil {
		t.Fatal(err)
	}
	v := Volume{ID: "d-example", Path: filepath.Join(s.Dir, "test.qcow2")}
	if err = NewVolume(ctx, v.Path, 1); err != nil {
		t.Fatal(err)
	}
	s.Volumes = []Volume{v}
	started := time.Now()
	if err = Start(ctx, s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Stop(context.Background(), s, true); err != nil {
			t.Error(err)
		}
	})
	t.Logf("temporary guest started, SSH port %d", s.SSHPort)
	var output []byte
	for {
		ssh := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-i", key, "-p", strconv.Itoa(s.SSHPort), "-o", "UserKnownHostsFile="+filepath.Join(s.Dir, "known_hosts"), "-o", "StrictHostKeyChecking=accept-new", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", img.User+"@127.0.0.1", "hostname; id -un; cat /sys/block/vd*/serial; rc-status | grep -E 'acpid|cloud-init|ssh'; ls -l /etc/acpi; uname -m")
		output, err = ssh.CombinedOutput()
		if err == nil {
			break
		}
		if ctx.Err() != nil || !Running(s) || time.Since(started) > 205*time.Second {
			tail, _ := os.ReadFile(LogPath(s))
			if len(tail) > 2400 {
				tail = tail[len(tail)-2400:]
			}
			t.Fatalf("SSH failed %v %s\n%s", err, output, tail)
		}
		time.Sleep(time.Second)
	}
	t.Logf("SSH response after %s: %s", time.Since(started).Round(time.Millisecond), output)
	if !strings.Contains(string(output), "meadowvm-test") || !strings.Contains(string(output), v.ID) || !strings.Contains(string(output), img.User) {
		t.Fatalf("unexpected guest response: %s", output)
	}
	forward := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-i", key, "-p", strconv.Itoa(s.Ports[0].Host), "-o", "UserKnownHostsFile="+filepath.Join(s.Dir, "known_hosts"), "-o", "StrictHostKeyChecking=accept-new", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", img.User+"@127.0.0.1", "hostname")
	if output, err := forward.CombinedOutput(); err != nil || !strings.Contains(string(output), "meadowvm-test") {
		t.Fatalf("additional host forward: %s %v", output, err)
	}
	t.Logf("isolated secondary forward 127.0.0.1:%d -> :22 verified", s.Ports[0].Host)
	if err = Stop(ctx, s, false); err != nil {
		t.Fatal(err)
	}
	if live, e := State(s); e != nil || live {
		t.Fatal("guest still active", live, e)
	}
}
