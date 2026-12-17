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

// This test uses a temporary Debian guest to read the runtime UEFI variables.
// No secure-boot state or executable is taken from the host.
func TestSecureGuest(t *testing.T) {
	dir := os.Getenv("MEADOWVM_SECURE_TEST_IMAGES")
	if dir == "" {
		t.Skip("opt-in, requires cached Debian 13 genericcloud image and enrolled firmware")
	}
	var img images.Image
	for _, i := range images.Catalog() {
		if i.User == "debian" {
			img = i
			break
		}
	}
	if img.ID == "" {
		t.Fatal("Debian not in host catalog")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 175*time.Second)
	defer cancel()
	s := testSpec(t)
	s.SecureBoot = true
	s.Desktop = true
	s.MemoryMiB = 1536
	s.CPUs = 2
	s.DiskGiB = 4
	s.Base = images.Path(dir, img)
	f, err := os.Open(s.Base)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, err = io.Copy(digest, f)
	f.Close()
	if err != nil || fmt.Sprintf("%x", digest.Sum(nil)) != img.SHA256 {
		t.Fatal("Debian digest mismatch")
	}
	key := filepath.Join(s.Dir, "secure-key")
	if err = exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key, "-C", "sb-test").Run(); err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if err = images.Seed(s.Seed, s.ID, "sb-check", img.User, strings.TrimSpace(string(pub))); err != nil {
		t.Fatal(err)
	}

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SSHPort = l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err = CreateDisk(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err = Start(ctx, s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Stop(context.Background(), s, true); err != nil {
			t.Error(err)
		}
	})
	start := time.Now()
	query := `set -eu
cd /sys/firmware/efi/efivars
boot=$(od -An -tu1 -j4 -N1 SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c | tr -d ' ')
setup=$(od -An -tu1 -j4 -N1 SetupMode-8be4df61-93ca-11d2-aa0d-00e098032b8c | tr -d ' ')
echo "SecureBoot=$boot SetupMode=$setup"
for file in PK-* KEK-* db-*;do test -s "$file";echo "$file $(stat -c%s "$file")";done
test "$boot" = 1 && test "$setup" = 0`
	for {
		cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-i", key, "-p", strconv.Itoa(s.SSHPort), "-o", "UserKnownHostsFile="+filepath.Join(s.Dir, "known_hosts"), "-o", "StrictHostKeyChecking=accept-new", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", img.User+"@127.0.0.1", query)
		output, err := cmd.CombinedOutput()
		if err == nil && strings.Contains(string(output), "SecureBoot=1 SetupMode=0") {
			t.Logf("verified in %.1fs: %s", time.Since(start).Seconds(), output)
			return
		}
		if ctx.Err() != nil || time.Since(start) > 155*time.Second || (cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 255) {
			serial, _ := os.ReadFile(LogPath(s))
			if len(serial) > 1000 {
				serial = serial[len(serial)-1000:]
			}
			t.Fatalf("secure boot probe failed: %s %v; serial: %q", output, err, serial)
		}
		time.Sleep(time.Second)
	}
}
