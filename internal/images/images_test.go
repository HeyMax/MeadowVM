package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Test the real cache path with a private transport. No socket, elevated
// permissions, internet access or external service is needed.
type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func cacheFixture(t *testing.T, body string) (Image, *int) {
	t.Helper()
	count := 0
	original := client
	t.Cleanup(func() { client = original })
	client = &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		count++
		return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	img := catalog("arm64")[0]
	img.URL = "https://fixture.invalid/image"
	img.Size = int64(len(body))
	img.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	return img, &count
}
func TestVerifiedCache(t *testing.T) {
	dir := t.TempDir()
	img, hits := cacheFixture(t, "good")
	for i := 0; i < 2; i++ {
		var last int64
		file, err := Ensure(context.Background(), dir, img, func(n, total int64) {
			if n < last || n > total || total != 4 {
				t.Fatalf("progress %d/%d", n, total)
			}
			last = n
		})
		if err != nil || last != 4 || file != Path(dir, img) || *hits != 1 {
			t.Fatalf("ensure %q %d hits=%d err=%v", file, last, *hits, err)
		}
		if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0444 {
			t.Fatalf("file mode %v %v", st, err)
		}
	}
	p := Path(dir, img)
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("FAIL"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(context.Background(), dir, img, nil); err != nil || *hits != 2 {
		t.Fatalf("revalidation %d %v", *hits, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "good" {
		t.Fatal("cache not repaired")
	}
}

func TestRejectedDownloads(t *testing.T) {
	dir := t.TempDir()
	img, hits := cacheFixture(t, "hash")
	path := Path(dir, img)
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{2, 4, 9} {
		bad := img
		bad.SHA256 = strings.Repeat("0", 64)
		bad.Size = size
		if _, err := Ensure(context.Background(), dir, bad, nil); !errors.Is(err, errDigest) {
			t.Fatalf("size %d: %v", size, err)
		}
		if b, _ := os.ReadFile(path); string(b) != "old" {
			t.Fatal("replaced old file on error")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Fatal("temp file leaked")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Ensure(ctx, dir, img, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "should-not-exist"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(context.Background(), dir, img, nil); err == nil {
		t.Fatal("cache symlink followed")
	}
	img.ID = "../escape"
	if _, err := Ensure(context.Background(), dir, img, nil); err == nil || *hits != 3 {
		t.Fatal("untrusted path allowed")
	}
}

func TestCatalog(t *testing.T) {
	for _, arch := range []string{"arm64", "amd64"} {
		imgs := catalog(arch)
		if len(imgs) < 8 || imgs[0].ID != "alpine-3.25.1" || imgs[1].ID != "debian-13-20260712-2537" || imgs[1].Arch != arch || imgs[1].User != "debian" || len(imgs[1].SHA256) != 64 || imgs[1].Size == 0 || !strings.HasPrefix(imgs[1].URL, "https://cloud.debian.org/") {
			t.Fatalf("invalid catalog: %+v", imgs)
		}
		if imgs[0].Arch != arch || len(imgs[0].SHA256) != 64 || imgs[0].Size == 0 || !strings.HasPrefix(imgs[0].URL, "https://dl-cdn.alpinelinux.org/") {
			t.Fatalf("%+v", imgs)
		}
	}
	if len(catalog("other")) != 0 {
		t.Error("unsupported architecture")
	}
}

func TestNoCloud(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seed.iso")
	key := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), bytes.Repeat([]byte{7}, 32)...))
	if err := Seed(path, "v-007", "web-01", "alpine", key+" comment"); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const b = 2048
	p := disk[16*b:]
	if string(p[1:6]) != "CD001" || strings.TrimSpace(string(p[40:72])) != "CIDATA" || int(binary.LittleEndian.Uint32(p[80:]))*b != len(disk) {
		t.Fatal("invalid descriptor")
	}
	root := disk[int(binary.LittleEndian.Uint32(p[158:]))*b:]
	files := map[string]string{}
	for root[0] != 0 {
		length := int(root[0])
		name := strings.ToLower(strings.TrimSuffix(string(root[33:33+root[32]]), ";1"))
		loc := int(binary.LittleEndian.Uint32(root[2:])) * b
		size := int(binary.LittleEndian.Uint32(root[10:]))
		if root[25] == 0 {
			files[name] = string(disk[loc : loc+size])
		}
		root = root[length:]
	}
	if !strings.Contains(files["meta-data"], "web-01") || !strings.Contains(files["meta-data"], "v-007") {
		t.Fatal(files)
	}
	for _, required := range []string{"#cloud-config", "ssh_pwauth: false", "disable_root: true", "lock_passwd: false", "hashed_passwd: '*'", "AuthenticationMethods publickey", "PasswordAuthentication no", "PermitRootLogin no", "emit_keys_to_console: false", key, "NOPASSWD:ALL"} {
		if !strings.Contains(files["user-data"], required) {
			t.Fatalf("missing %s", required)
		}
	}
	if strings.Contains(files["user-data"], "comment") {
		t.Fatal("SSH key comment leaked")
	}
	for _, args := range [][4]string{{"v-007", "foo\nruncmd:", "alpine", key}, {"v-007", "web", "root", key}, {"v-007", "web", "user", "ssh-ed25519 invalid"}, {"v-007", "web", "user", key + "\nfoo"}} {
		if Seed(path, args[0], args[1], args[2], args[3]) == nil {
			t.Fatal("invalid seed accepted")
		}
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(disk, after) {
		t.Fatal("old seed overwritten")
	}
	if tool, err := exec.LookPath("bsdtar"); err == nil {
		out, err := exec.Command(tool, "-tf", path).CombinedOutput()
		t.Logf("bsdtar: %s", out)
		if err != nil || !strings.Contains(strings.ToLower(string(out)), "user-data") {
			t.Fatalf("invalid iso: %v", err)
		}
	}
}

// TestOfficialDownload verifies the release path against Alpine's CDN. This
// downloads one full native image into the test runner's temporary directory.
func TestOfficialDownload(t *testing.T) {
	if os.Getenv("MEADOWVM_TEST_DOWNLOAD") != "1" {
		t.Skip("set MEADOWVM_TEST_DOWNLOAD=1 to fetch the native image")
	}
	imgs := Catalog()
	if len(imgs) == 0 {
		t.Skip("no image for current architecture")
	}
	img := imgs[0]
	root := t.TempDir()
	var last int64
	count := 0
	got, err := Ensure(context.Background(), root, img, func(received, total int64) {
		count++
		if received < last || received > total || total != img.Size {
			t.Errorf("invalid progress %d of %d", received, total)
		}
		last = received
	})
	if err != nil {
		t.Fatal(err)
	}
	if last != img.Size || got != Path(root, img) {
		t.Fatal("incomplete verified image")
	}
	t.Logf("verified %s %d bytes, %d progress updates", img.ID, last, count)
}

func TestDebianConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "debian.iso")
	key := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), bytes.Repeat([]byte{7}, 32)...))
	if err := Seed(file, "v-test", "debian-server", "debian", key); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"groups: [sudo]", "shell: /bin/bash", "lock_passwd: true", "AuthenticationMethods publickey", "PermitRootLogin no", "package_update: false", "package_upgrade: false", key} {
		if !bytes.Contains(payload, []byte(field)) {
			t.Fatalf("missing seed data %s", field)
		}
	}
	for _, field := range []string{"doas", "wheel", "lock_passwd: false"} {
		if bytes.Contains(payload, []byte(field)) {
			t.Fatalf("Alpine-specific field %s in Debian seed", field)
		}
	}
}

func TestCatalogSeedProfiles(t *testing.T) {
	key := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), bytes.Repeat([]byte{9}, 32)...))
	for _, arch := range []string{"arm64", "amd64"} {
		identities := map[string]bool{}
		for _, img := range catalog(arch) {
			if identities[img.ID] || img.Arch != arch || img.MinDiskGiB < 2 || img.MinMemoryMiB < 512 || !strings.HasPrefix(img.Source, "https://") || !strings.HasPrefix(img.URL, "https://") || img.Published == "" || img.Size <= 0 || len(img.SHA256) != 64 || strings.Contains(img.URL, "latest") {
				t.Fatalf("invalid or floating catalog pin: %+v", img)
			}
			identities[img.ID] = true
			if img.Support != "tested" && img.Support != "preview" && img.Support != "legacy" {
				t.Fatal(img.Support)
			}
			seed := filepath.Join(t.TempDir(), "seed.iso")
			if err := Seed(seed, "v-0123", "guest", img.User, key); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(seed)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{`name: "` + img.User + `"`, key, "AuthenticationMethods publickey", "PermitRootLogin no", "PasswordAuthentication no", "KbdInteractiveAuthentication no", "package_update: false"} {
				if !bytes.Contains(b, []byte(field)) {
					t.Fatalf("%s missing %s", img.ID, field)
				}
			}
			if img.User == "fedora" {
				for _, item := range []string{"preserve_hostname: true", "cloud-init-per, instance, meadowvm-hostname", "path: /etc/hostname", "/usr/bin/hostname, \"guest\""} {
					if !bytes.Contains(b, []byte(item)) {
						t.Fatalf("Fedora hostname setup missing %q", item)
					}
				}
				if bytes.Contains(b, []byte("local-hostname:")) {
					t.Fatal("Fedora cannot use the early D-Bus based hostname setter")
				}
			} else if !bytes.Contains(b, []byte("local-hostname: \"guest\"")) || bytes.Contains(b, []byte("meadowvm-hostname")) {
				t.Fatalf("Fedora-specific hostname logic leaked into %s", img.ID)
			}
			if img.User != "alpine" && bytes.Contains(b, []byte("doas")) {
				t.Fatal("non-Alpine seed leaked Alpine-specific files")
			}
			group := "wheel"
			if img.User == "ubuntu" || img.User == "debian" {
				group = "sudo"
			}
			if !bytes.Contains(b, []byte("groups: ["+group+"]")) {
				t.Fatalf("%s wrong group", img.ID)
			}
		}
	}
}
