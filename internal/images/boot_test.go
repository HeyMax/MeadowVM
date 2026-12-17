package images

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestBIOSSeed also works on Apple Silicon, via qemu-system-x86_64 TCG.
// Explicit opt-in: the normal suite needs neither QEMU nor a cloud image.
func TestBIOSSeed(t *testing.T) {
	dir := os.Getenv("MEADOWVM_BIOS_IMAGE_DIR")
	if dir == "" {
		t.Skip("set MEADOWVM_BIOS_IMAGE_DIR to a pre-populated amd64 cache")
	}
	bootGuest(t, dir, catalog("amd64")[0])
}

func TestDebianSeed(t *testing.T) {
	dir := os.Getenv("MEADOWVM_DEBIAN_IMAGE_DIR")
	if dir == "" {
		t.Skip("set MEADOWVM_DEBIAN_IMAGE_DIR to a pre-populated Debian cache")
	}
	arch := os.Getenv("MEADOWVM_DEBIAN_ARCH")
	if arch == "" {
		arch = runtime.GOARCH
	}
	if arch != "amd64" && !(arch == "arm64" && runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") {
		t.Skip("supported here: x86_64 TCG and native Apple Silicon")
	}
	bootGuest(t, dir, catalog(arch)[1])
}

func TestCatalogGuest(t *testing.T) {
	dir, id := os.Getenv("MEADOWVM_GUEST_IMAGE_DIR"), os.Getenv("MEADOWVM_GUEST_IMAGE")
	if dir == "" || id == "" {
		t.Skip("set MEADOWVM_GUEST_IMAGE and MEADOWVM_GUEST_IMAGE_DIR")
	}
	arch := os.Getenv("MEADOWVM_GUEST_ARCH")
	if arch == "" {
		arch = runtime.GOARCH
	}
	if arch == "arm64" && (runtime.GOOS != "darwin" || runtime.GOARCH != "arm64") {
		t.Skip("arm64 harness requires Apple Silicon")
	}
	for _, img := range catalog(arch) {
		if img.ID == id {
			bootGuest(t, dir, img)
			return
		}
	}
	t.Fatalf("unknown catalog item %s/%s", id, arch)
}

func bootGuest(t *testing.T, dir string, img Image) {
	t.Helper()

	if _, err := os.Stat(Path(dir, img)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	base, err := Ensure(ctx, dir, img, nil)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = root
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%s: %v: %s", name, e, out)
		}
	}
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "boot-test", "-f", "key")
	pub, e := os.ReadFile(filepath.Join(root, "key.pub"))
	if e != nil {
		t.Fatal(e)
	}
	if e = Seed(filepath.Join(root, "seed.iso"), "v-test", "cloud-test", img.User, strings.TrimSpace(string(pub))); e != nil {
		t.Fatal(e)
	}
	run("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, "disk.qcow2", fmt.Sprintf("%dG", max(3, img.MinDiskGiB)))
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	binary, machine, accel, cpu, guestArch := "qemu-system-x86_64", "q35,smm=off", "tcg", "max", "x86_64"
	if img.Arch == "arm64" {
		binary, machine, accel, cpu, guestArch = "qemu-system-aarch64", "virt", "hvf", "host", "aarch64"
	}
	q := exec.CommandContext(ctx, binary, "-no-user-config", "-nodefaults", "-display", "none", "-monitor", "none", "-qmp", "stdio", "-machine", machine, "-accel", accel, "-cpu", cpu, "-smp", "2", "-m", fmt.Sprint(max(768, img.MinMemoryMiB)),
		"-serial", "file:serial.log", "-drive", "if=none,id=root,file=disk.qcow2,format=qcow2", "-device", "virtio-blk-pci,drive=root,bootindex=1", "-drive", "if=none,id=seed,file=seed.iso,format=raw,readonly=on", "-device", "virtio-blk-pci,drive=seed", "-device", "virtio-rng-pci",
		"-netdev", "user,id=net0,restrict=on,hostfwd=tcp:127.0.0.1:"+port+"-:22", "-device", "virtio-net-pci,netdev=net0,romfile=")
	if img.Arch == "arm64" {
		exe, err := exec.LookPath(binary)
		if err != nil {
			t.Fatal(err)
		}
		q.Args = append(q.Args, "-bios", filepath.Join(filepath.Dir(exe), "../share/qemu/edk2-aarch64-code.fd"))
	}
	q.Dir = root
	q.Stderr = os.Stderr
	monitor, e := q.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	defer monitor.Close()
	if e = q.Start(); e != nil {
		t.Fatal(e)
	}
	ended := make(chan error, 1)
	go func() { ended <- q.Wait(); close(ended) }()
	defer func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
		}
		if t.Failed() {
			tail, _ := os.ReadFile(filepath.Join(root, "serial.log"))
			if len(tail) > 3200 {
				tail = tail[len(tail)-3200:]
			}
			t.Logf("serial tail: %s", tail)
		}
	}()
	elevate, extra := "doas -n", "doas -n rc-status -a | grep acpid"
	if img.User != "alpine" {
		elevate, extra = "sudo -n", "grep ^PRETTY_NAME /etc/os-release"
	}
	guestCheck := fmt.Sprintf(`set -e
hostname
uname -m
id -un
%[1]s id -u
%[1]s cloud-init status --wait --long
df -h /
test "$(df -k / | tail -n 1 | awk '{print $2}')" -gt 2000000
%[1]s /usr/sbin/sshd -T | grep -iE '^(passwordauthentication|permitrootlogin|authenticationmethods|kbdinteractiveauthentication) '
%[2]s`, elevate, extra)
	failures := 0
	for {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for NoCloud")
		case err := <-ended:
			t.Fatalf("QEMU exited: %v", err)
		case <-time.After(time.Second):
		}
		ssh := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=known_hosts", "-i", "key", "-p", port, img.User+"@127.0.0.1",
			guestCheck)
		ssh.Dir = root
		output, err := ssh.CombinedOutput()
		if err == nil {
			t.Logf("guest: %s", output)
			for _, want := range []string{"cloud-test\n" + guestArch + "\n" + img.User + "\n0\n", "status: done", "extended_status: done", "passwordauthentication no", "permitrootlogin no", "kbdinteractiveauthentication no", "authenticationmethods publickey"} {
				if !strings.Contains(strings.ToLower(string(output)), want) {
					t.Fatalf("missing %q", want)
				}
			}
			if _, e = fmt.Fprintln(monitor, `{"execute":"qmp_capabilities"}
{"execute":"system_powerdown"}`); e != nil {
				t.Fatal(e)
			}
			select {
			case err := <-ended:
				if err != nil {
					t.Fatalf("unexpected shutdown: %v", err)
				}
				t.Log("QMP system_powerdown: clean exit")
			case <-time.After(35 * time.Second):
				t.Fatal("QMP powerdown timeout")
			}
			return
		}
		if strings.Contains(string(output), "Permission denied") {
			failures++
		}
		if failures >= 10 || ssh.ProcessState != nil && ssh.ProcessState.ExitCode() != 255 {
			t.Fatalf("guest: %s %v", output, err)
		}
	}
}
