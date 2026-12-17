// Package backup exports private, offline system disk backups. The checksum
// file detects damage. It is not a signature or a trust boundary for imports.
package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode"
	"unsafe"
)

const (
	manifest    = "SHA256SUMS"
	disk        = "system.qcow2"
	meta        = "metadata.json"
	maxMetadata = 1 << 20
)

var payload = [...]string{"id_ed25519", "id_ed25519.pub", "known_hosts", meta, "seed.iso", disk}

// Export runs under the VM driver's cooperative lock and never modifies the
// source disk or its snapshots. The caller supplies the detached VM metadata.
func Export(ctx context.Context, srcVMDir, dstBackupDir string, metadata []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := metadataOK(metadata); err != nil {
		return err
	}
	if err := checkDir(srcVMDir, true); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(srcVMDir, "qemu.log"), os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("请先停止云主机并等待磁盘操作结束: %w", err)
	}
	entries, err := os.ReadDir(srcVMDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "id_ed25519", "id_ed25519.pub", "seed.iso", "known_hosts", disk, "qemu.log", "console.log", "instance.json":
		default:
			return fmt.Errorf("unexpected instance file %q", entry.Name())
		}
		if _, err = checkFile(filepath.Join(srcVMDir, entry.Name()), false); err != nil {
			return err
		}
	}
	return publish(ctx, dstBackupDir, func(tmp string) error {
		var sums strings.Builder
		for _, name := range payload {
			src := filepath.Join(srcVMDir, name)
			dst := filepath.Join(tmp, name)
			var digest string
			switch name {
			case meta:
				digest = hash(metadata)
				err = save(dst, metadata)
			case disk:
				if err = flatten(ctx, src, dst); err == nil {
					digest, err = stream(ctx, dst, "", true)
				}
			default:
				if name == "known_hosts" {
					if _, e := os.Lstat(src); errors.Is(e, os.ErrNotExist) {
						continue
					}
				}
				digest, err = stream(ctx, src, dst, false)
			}
			if err != nil {
				return fmt.Errorf("export %s: %w", name, err)
			}
			fmt.Fprintf(&sums, "%s  %s\n", digest, name)
		}
		return save(filepath.Join(tmp, manifest), []byte(sums.String()))
	})
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func metadataOK(b []byte) error {
	if len(b) > maxMetadata || !json.Valid(b) || bytes.TrimSpace(b)[0] != '{' {
		return errors.New("invalid instance metadata")
	}
	return nil
}

// Read is suitable for listing backups: inspect file metadata, hash the
// bounded metadata JSON and report physically allocated bytes, not capacity.
func Read(dir string) (metadata []byte, allocated int64, err error) {
	metadata, allocated, _, err = inventory(dir)
	return
}

func inventory(dir string) ([]byte, int64, map[string]string, error) {
	if err := checkDir(dir, true); err != nil {
		return nil, 0, nil, err
	}
	raw, err := smallFile(filepath.Join(dir, manifest), 2048)
	if err != nil {
		return nil, 0, nil, err
	}
	checks := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || len(digest) != 64 || checks[name] != "" {
			return nil, 0, nil, errors.New("invalid or duplicate SHA256SUMS entry")
		}
		if _, err = hex.DecodeString(digest); err != nil {
			return nil, 0, nil, err
		}
		allowed := false
		for _, item := range payload {
			if name == item {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, 0, nil, fmt.Errorf("unexpected checksum filename %q", name)
		}
		checks[name] = digest
	}
	for _, item := range payload {
		if item != "known_hosts" && checks[item] == "" {
			return nil, 0, nil, fmt.Errorf("missing checksum: %s", item)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, nil, err
	}
	if len(entries) != len(checks)+1 {
		return nil, 0, nil, errors.New("backup file count does not match SHA256SUMS")
	}
	var allocated int64
	for _, f := range entries {
		if f.Name() != manifest && checks[f.Name()] == "" {
			return nil, 0, nil, fmt.Errorf("unexpected file %q", f.Name())
		}
		st, err := checkFile(filepath.Join(dir, f.Name()), true)
		if err != nil {
			return nil, 0, nil, err
		}
		allocated += st.Sys().(*syscall.Stat_t).Blocks * 512
	}
	metadata, err := smallFile(filepath.Join(dir, meta), maxMetadata)
	if err != nil {
		return nil, 0, nil, err
	}
	if hash(metadata) != checks[meta] {
		return nil, 0, nil, errors.New("metadata checksum mismatch")
	}
	if err = metadataOK(metadata); err != nil {
		return nil, 0, nil, err
	}
	return metadata, allocated, checks, nil
}

// Restore only publishes an instance once every copied byte has been checked.
// The backup metadata must still be exactly what the manager inspected.
func Restore(ctx context.Context, srcBackupDir, dstVMDir string, expectedMetadata []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	metadata, _, checks, err := inventory(srcBackupDir)
	if err != nil {
		return err
	}
	if !bytes.Equal(metadata, expectedMetadata) {
		return errors.New("backup metadata changed")
	}
	return publish(ctx, dstVMDir, func(tmp string) error {
		for _, name := range payload {
			if name == meta || checks[name] == "" {
				continue
			}
			got, e := stream(ctx, filepath.Join(srcBackupDir, name), filepath.Join(tmp, name), true)
			if e != nil {
				return e
			}
			if got != checks[name] {
				return fmt.Errorf("checksum mismatch: %s", name)
			}
		}
		if err := standalone(ctx, filepath.Join(tmp, disk)); err != nil {
			return err
		}
		return save(filepath.Join(tmp, "instance.json"), metadata)
	})
}

func checkDir(dir string, private bool) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid directory: %q", dir)
	}
	for p := dir; p != "/"; p = filepath.Dir(p) {
		st, e := os.Lstat(p)
		if e != nil {
			return e
		}
		if runtime.GOOS == "darwin" && (p == "/var" || p == "/tmp") && p != dir {
			// macOS has absolute temporary paths under these system aliases.
			if link, err := os.Readlink(p); err == nil && link == "private"+p {
				continue
			}
		}
		if !st.IsDir() {
			return fmt.Errorf("directory is a symlink or not a directory: %s", p)
		}
		if p == dir && private && (st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid())) {
			return fmt.Errorf("directory must be private (0700): %s", p)
		}
	}
	return nil
}

func checkFile(path string, strict bool) (os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	s := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || s.Nlink != 1 || s.Uid != uint32(os.Geteuid()) || strict && st.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("unsafe file: %s", path)
	}
	return st, nil
}

func openFile(path string, strict bool) (*os.File, error) {
	st, err := checkFile(path, strict)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) {
		f.Close()
		return nil, fmt.Errorf("file changed: %s", path)
	}
	return f, nil
}

func smallFile(path string, max int64) ([]byte, error) {
	f, err := openFile(path, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if int64(len(b)) > max {
		return nil, fmt.Errorf("oversized file: %s", path)
	}
	return b, err
}

func save(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

// stream computes the digest as files are copied. Seek over zero blocks to
// avoid expanding holes in sparse qcow2 files; memory usage stays bounded.
func stream(ctx context.Context, src, dst string, strict bool) (string, error) {
	in, err := openFile(src, strict)
	if err != nil {
		return "", err
	}
	defer in.Close()
	var out *os.File
	if dst != "" {
		out, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		defer out.Close()
	}
	h := sha256.New()
	var length int64
	buf, zero := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		n, e := in.Read(buf)
		if n > 0 {
			length += int64(n)
			h.Write(buf[:n])
			if out != nil {
				if bytes.Equal(buf[:n], zero[:n]) {
					_, err = out.Seek(int64(n), io.SeekCurrent)
				} else {
					_, err = out.Write(buf[:n])
				}
				if err != nil {
					return "", err
				}
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
	}
	if out != nil {
		if err = out.Truncate(length); err != nil {
			return "", err
		}
		if err = out.Sync(); err != nil {
			return "", err
		}
		if err = out.Close(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func publish(ctx context.Context, dst string, build func(string) error) error {
	if filepath.Clean(dst) != dst || strings.IndexFunc(dst, unicode.IsControl) >= 0 {
		return errors.New("unclean destination")
	}
	parent := filepath.Dir(dst)
	if err := checkDir(parent, true); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		if err == nil {
			return os.ErrExist
		}
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".cold-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = build(tmp); err != nil {
		return err
	}
	if err = syncDir(tmp); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = noReplace(tmp, dst); err != nil {
		return err
	}
	return syncDir(parent)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// The frozen syscall package lacks a portable rename-no-replace wrapper.
// Use the native exclusive rename flags rather than a racy existence check.
func noReplace(src, dst string) error {
	var nr, flag uintptr
	switch {
	case runtime.GOOS == "darwin":
		nr, flag = 488, 4 // renameatx_np, RENAME_EXCL
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
		nr, flag = 316, 1 // renameat2, RENAME_NOREPLACE
	case runtime.GOOS == "linux" && runtime.GOARCH == "arm64":
		nr, flag = 276, 1
	default:
		return errors.New("atomic backup publication unavailable on this host")
	}
	a, err := syscall.BytePtrFromString(src)
	if err != nil {
		return err
	}
	b, err := syscall.BytePtrFromString(dst)
	if err != nil {
		return err
	}
	// Both paths are absolute, so the directory file descriptor is ignored.
	_, _, e := syscall.Syscall6(nr, 0, uintptr(unsafe.Pointer(a)), 0, uintptr(unsafe.Pointer(b)), flag, 0)
	if e != 0 {
		return &os.LinkError{Op: "rename-exclusive", Old: src, New: dst, Err: e}
	}
	return nil
}
