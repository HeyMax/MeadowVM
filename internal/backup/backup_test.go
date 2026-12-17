package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

var sample = []byte("{\"id\":\"v-0123456789ab\",\"name\":\"test\",\"snapshots\":[]}")

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func mkdir(t *testing.T, parent, name string) string {
	t.Helper()
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("path should not exist: %s (%v)", path, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".cold-*")); len(left) > 0 {
		t.Fatalf("staging dir left behind: %v", left)
	}
}
func command(t *testing.T, bin string, args ...string) {
	t.Helper()
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %s: %v", bin, args, out, err)
	}
}
func fixture(t *testing.T, hosts bool) (root, src, bak, dst string) {
	t.Helper()
	for _, name := range []string{"qemu-img", "qemu-io"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s unavailable", name)
		}
	}
	root = mkdir(t, t.TempDir(), "private")
	src = mkdir(t, root, "vm")
	bak = filepath.Join(root, "backup")
	dst = filepath.Join(root, "restored")
	for _, name := range []string{"seed.iso", "id_ed25519", "id_ed25519.pub", "instance.json", "console.log", "qemu.log"} {
		write(t, filepath.Join(src, name), []byte("sample-"+name))
	}
	if hosts {
		write(t, filepath.Join(src, "known_hosts"), []byte("test-known-host"))
	}
	base := filepath.Join(root, "base.qcow2")
	image := filepath.Join(src, disk)
	command(t, "qemu-img", "create", "-q", "-f", "qcow2", base, "512M")
	command(t, "qemu-io", "-f", "qcow2", "-c", "write -P 0x11 0 4k", base)
	command(t, "qemu-img", "create", "-q", "-f", "qcow2", "-b", base, "-F", "qcow2", image)
	command(t, "qemu-img", "snapshot", "-c", "before", image)
	command(t, "qemu-io", "-f", "qcow2", "-c", "write -P 0x22 2M 4k", image)
	return
}

func TestColdBackup(t *testing.T) {
	ctx := context.Background()
	for _, hosts := range []bool{false, true} {
		t.Run(fmt.Sprintf("known_hosts=%v", hosts), func(t *testing.T) {
			root, src, bak, dst := fixture(t, hosts)
			if err := Export(ctx, src, bak, sample); err != nil {
				t.Fatal(err)
			}
			b, used, err := Read(bak)
			if err != nil || !bytes.Equal(b, sample) || used <= 0 || used > 8<<20 {
				t.Fatalf("read: %s %d %v", b, used, err)
			}
			if err = Export(ctx, src, bak, sample); !errors.Is(err, os.ErrExist) {
				t.Fatalf("overwrote backup: %v", err)
			}
			command(t, "qemu-img", "compare", filepath.Join(src, disk), filepath.Join(bak, disk))
			if err = os.Remove(filepath.Join(root, "base.qcow2")); err != nil {
				t.Fatal(err)
			}
			if err = Restore(ctx, bak, dst, append(bytes.Clone(sample), '\n')); err == nil {
				t.Fatal("accepted changed metadata")
			}
			absent(t, dst)
			if err = Restore(ctx, bak, dst, sample); err != nil {
				t.Fatal(err)
			}
			if err = Restore(ctx, bak, dst, sample); !errors.Is(err, os.ErrExist) {
				t.Fatalf("overwrote restored VM: %v", err)
			}
			command(t, "qemu-io", "-r", "-f", "qcow2", "-c", "read -P 0x11 0 4k", "-c", "read -P 0x22 2M 4k", filepath.Join(dst, disk))
			if !bytes.Equal(read(t, filepath.Join(dst, "instance.json")), sample) {
				t.Fatal("wrong metadata")
			}
			for _, name := range []string{"id_ed25519", "id_ed25519.pub", "seed.iso"} {
				if !bytes.Equal(read(t, filepath.Join(src, name)), read(t, filepath.Join(dst, name))) {
					t.Fatal(name)
				}
			}
			if _, err = os.Stat(filepath.Join(dst, "known_hosts")); (err == nil) != hosts {
				t.Fatalf("known_hosts: %v", err)
			}
			for _, d := range []string{bak, dst} {
				if err = checkDir(d, true); err != nil {
					t.Fatal(err)
				}
				all, _ := os.ReadDir(d)
				for _, e := range all {
					if _, err = checkFile(filepath.Join(d, e.Name()), true); err != nil {
						t.Fatal(err)
					}
				}
				if err = standalone(ctx, filepath.Join(d, disk)); err != nil {
					t.Fatal(err)
				}
				absent(t, filepath.Join(d, "console.log"))
			}
		})
	}
}
func TestNoReplace(t *testing.T) {
	root := mkdir(t, t.TempDir(), "private")
	src := mkdir(t, root, "staging")
	dst := mkdir(t, root, "already-present")
	if err := noReplace(src, dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected EEXIST, got %v", err)
	}
	if err := noReplace(src, filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
}
func TestConcurrentPublish(t *testing.T) {
	root := mkdir(t, t.TempDir(), "private")
	dst := filepath.Join(root, "backup")
	var wg sync.WaitGroup
	result := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result <- publish(context.Background(), dst, func(_ string) error { return nil })
		}()
	}
	wg.Wait()
	close(result)
	successes := 0
	for err := range result {
		if err == nil {
			successes++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("published %d times", successes)
	}
}
func TestCorruption(t *testing.T) {
	ctx := context.Background()
	root, src, bak, dst := fixture(t, true)
	if err := Export(ctx, src, bak, sample); err != nil {
		t.Fatal(err)
	}
	for _, name := range payload {
		p := filepath.Join(bak, name)
		content := read(t, p)
		write(t, p, append(bytes.Clone(content), 'x'))
		if name == disk {
			if _, _, e := Read(bak); e != nil {
				t.Fatalf("listing should not read disk contents: %v", e)
			}
		}
		if err := Restore(ctx, bak, dst, sample); err == nil {
			t.Fatalf("accepted altered %s", name)
		}
		absent(t, dst)
		write(t, p, content)
	}
	p := filepath.Join(bak, manifest)
	sums := read(t, p)
	for _, bad := range []string{"../id_ed25519", "/tmp/secret", "metadata.json", "known_hosts\netc", "id_ed25519.bak"} {
		write(t, p, []byte(strings.Replace(string(sums), "  id_ed25519\n", "  "+bad+"\n", 1)))
		if _, _, e := Read(bak); e == nil {
			t.Fatalf("accepted manifest path %q", bad)
		}
		if err := Restore(ctx, bak, dst, sample); err == nil {
			t.Fatalf("restored %q", bad)
		}
		absent(t, dst)
	}
	write(t, p, sums)
	link := filepath.Join(root, "other")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	if err := Export(ctx, link, dst, sample); err == nil {
		t.Fatal("accepted linked source")
	}
	if err := Restore(ctx, bak, filepath.Join(link, "dst"), sample); err == nil {
		t.Fatal("accepted linked parent")
	}
	if err := Restore(ctx, bak, root+"/../dst", sample); err == nil {
		t.Fatal("accepted unclean path")
	}
	if err := os.Symlink(p, filepath.Join(bak, "bad")); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, bak, dst, sample); err == nil {
		t.Fatal("accepted unexpected symlink")
	}
	if err := os.Remove(filepath.Join(bak, "bad")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(bak, "seed.iso")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, "seed.iso"), filepath.Join(bak, "seed.iso")); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, bak, dst, sample); err == nil {
		t.Fatal("accepted seed symlink")
	}
	absent(t, dst)
}
func TestBusyAndLinks(t *testing.T) {
	root, src, bak, _ := fixture(t, false)
	lock, err := os.OpenFile(filepath.Join(src, "qemu.log"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = Export(ctx, src, bak, sample); err == nil {
		t.Fatal("exported active disk")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, "base.qcow2")
	if err = os.Rename(base, base+".original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(base+".original", base); err != nil {
		t.Fatal(err)
	}
	if err = Export(ctx, src, bak, sample); err == nil {
		t.Fatal("accepted backing symlink")
	}
	if err = os.Symlink(base, filepath.Join(src, "known_hosts")); err != nil {
		t.Fatal(err)
	}
	if err = Export(ctx, src, bak, sample); err == nil {
		t.Fatal("accepted source symlink")
	}
	cancel()
	if err = Export(ctx, src, bak, sample); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	absent(t, bak)
}

func TestRejectsNonStandaloneWithUpdatedChecksum(t *testing.T) {
	ctx := context.Background()
	_, src, bak, dst := fixture(t, false)
	if err := Export(ctx, src, bak, sample); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bak, disk)
	sumPath := filepath.Join(bak, manifest)
	old := hash(read(t, target))
	sums := string(read(t, sumPath))
	command(t, "qemu-img", "snapshot", "-c", "hidden", target)
	for _, bad := range [][]byte{read(t, target), read(t, filepath.Join(src, disk)), []byte("not qcow2")} {
		write(t, target, bad)
		write(t, sumPath, []byte(strings.Replace(sums, old, hash(bad), 1)))
		if err := Restore(ctx, bak, dst, sample); err == nil {
			t.Fatal("accepted invalid standalone disk")
		}
		absent(t, dst)
	}
}

func TestPrivateFiles(t *testing.T) {
	root := mkdir(t, t.TempDir(), "private")
	ctx := context.Background()
	for _, body := range [][]byte{nil, []byte("null"), []byte("{"), []byte("[]"), bytes.Repeat([]byte(" "), maxMetadata+1)} {
		if metadataOK(body) == nil {
			t.Fatal("accepted invalid metadata")
		}
	}
	path := filepath.Join(root, meta)
	write(t, path, sample)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := smallFile(path, maxMetadata); err == nil {
		t.Fatal("accepted unprotected metadata")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(root, "extra")); err != nil {
		t.Fatal(err)
	}
	if _, err := openFile(path, true); err == nil {
		t.Fatal("accepted a second hard link")
	}
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := publish(ctx, filepath.Join(root, "test"), func(_ string) error { return nil }); err == nil {
		t.Fatal("accepted exposed backup parent")
	}
}
