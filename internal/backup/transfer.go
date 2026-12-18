package backup

// A transfer is a private point-to-point stream between authenticated peers.
// It has no sender-supplied paths, file modes, compression or link entries.
// The transcript digest detects corruption; it is not authentication.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const (
	transferMagic = "MeadowVM\x00cold\x01"
	transferEnd   = "\x00END\x01"
)

// Order and bounds are part of the wire version. An absent known_hosts is
// represented by zero length. Metadata is a separate bounded, first frame.
var transferFiles = [...]struct {
	name  string
	limit int64
}{
	{"id_ed25519", 64 << 10}, {"id_ed25519.pub", 64 << 10}, {"known_hosts", 1 << 20}, {"seed.iso", 32 << 20}, {disk, 0},
}

// CheckTransferSource is deliberately read-only. In particular inspect the
// backing name BEFORE allowing qemu-img to resolve a path or a protocol.
func CheckTransferSource(dir, base string, capacity int64) error {
	if err := checkDir(dir, true); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "qemu.log", "console.log", "instance.json", disk, "seed.iso", "id_ed25519", "id_ed25519.pub", "known_hosts":
		default:
			return errors.New("实例目录包含未支持的文件或设备")
		}
		if _, err = checkFile(filepath.Join(dir, entry.Name()), false); err != nil {
			return err
		}
	}
	for _, file := range transferFiles {
		st, e := checkFile(filepath.Join(dir, file.name), false)
		if file.name == "known_hosts" && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		if file.name != "known_hosts" && st.Size() == 0 || file.limit > 0 && st.Size() > file.limit {
			return fmt.Errorf("invalid size: %s", file.name)
		}
	}
	return checkTransferDisk(filepath.Join(dir, disk), base, capacity)
}

func checkTransferDisk(path, base string, capacity int64) error {
	if capacity < 2<<30 || capacity > 256<<30 {
		return errors.New("无效的迁移磁盘容量")
	}
	f, err := openFile(path, false)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [80]byte
	if _, err = io.ReadFull(f, b[:]); err != nil {
		return err
	}
	be := binary.BigEndian
	if be.Uint64(b[24:]) != uint64(capacity) || be.Uint32(b[60:]) != 0 || be.Uint64(b[64:]) != 0 {
		return errors.New("系统盘容量不符或包含未移除的快照")
	}
	if be.Uint32(b[4:]) == 3 && be.Uint64(b[72:])&7 != 0 {
		return errors.New("拒绝不干净、损坏或依赖外部数据的系统盘")
	}
	if base != "" {
		offset, length := be.Uint64(b[8:]), be.Uint32(b[16:])
		if offset < 72 || offset > 2<<20 || length > 1023 || int(length) != len(base) {
			return errors.New("系统盘依赖与可信基础镜像不符")
		}
		name := make([]byte, length)
		if _, err = f.ReadAt(name, int64(offset)); err != nil || string(name) != base {
			return errors.New("系统盘引用了其他路径")
		}
	}
	return header(path, base != "")
}

type cancelReader struct {
	ctx context.Context
	src io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if n == 0 && len(p) > 0 && err == nil {
		return 0, io.ErrNoProgress
	}
	return n, err
}

// ExportTransfer flattens the disk under the normal backup lease. The
// manager's transient state remains held throughout sending, including EOF.
func ExportTransfer(ctx context.Context, dir, base, parent string, capacity int64, metadata []byte, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkDir(parent, true); err != nil {
		return err
	}
	if err := CheckTransferSource(dir, base, capacity); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".send-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "archive")
	if err = Export(ctx, dir, archive, metadata); err != nil {
		return err
	}
	return writeTransfer(ctx, archive, capacity, w)
}

func writeTransfer(ctx context.Context, dir string, capacity int64, w io.Writer) error {
	raw, _, checks, err := inventory(dir)
	if err != nil {
		return err
	}
	if err = checkTransferDisk(filepath.Join(dir, disk), "", capacity); err != nil {
		return err
	}
	transcript := sha256.New()
	out := io.MultiWriter(w, transcript)
	if _, err = io.WriteString(out, transferMagic); err != nil {
		return err
	}
	if err = binary.Write(out, binary.BigEndian, uint32(len(raw))); err != nil {
		return err
	}
	if _, err = out.Write(raw); err != nil {
		return err
	}
	for _, item := range transferFiles {
		if err = ctx.Err(); err != nil {
			return err
		}
		if item.name == "known_hosts" && checks[item.name] == "" {
			if err = binary.Write(out, binary.BigEndian, uint64(0)); err != nil {
				return err
			}
			continue
		}
		f, e := openFile(filepath.Join(dir, item.name), true)
		if e != nil {
			return e
		}
		st, e := f.Stat()
		if e != nil {
			f.Close()
			return e
		}
		n := st.Size()
		if !validSize(item.name, item.limit, n, capacity) {
			f.Close()
			return fmt.Errorf("invalid size: %s", item.name)
		}
		if err = binary.Write(out, binary.BigEndian, uint64(n)); err != nil {
			f.Close()
			return err
		}
		digest := sha256.New()
		_, e = io.CopyN(io.MultiWriter(out, digest), cancelReader{ctx, f}, n)
		f.Close()
		if e != nil {
			return e
		}
		if hex.EncodeToString(digest.Sum(nil)) != checks[item.name] {
			return errors.New("传输前备份校验失败")
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = io.WriteString(out, transferEnd); err != nil {
		return err
	}
	_, err = io.Copy(w, bytes.NewReader(transcript.Sum(nil)))
	return err
}

func validSize(name string, limit, n, capacity int64) bool {
	if name == disk {
		limit = capacity + capacity/8 + (16 << 20)
	}
	return n >= 0 && (n > 0 || name == "known_hosts") && n <= limit
}

// Received owns a private temporary directory. Always defer Close, even
// following a successful Publish. Closing never removes a published VM.
type Received struct{ dir string }

func (t *Received) Close() error {
	if t.dir == "" {
		return nil
	}
	return os.RemoveAll(t.dir)
}

// ReceiveTransfer only returns after the end marker, digest and EOF have
// been verified. validate must reject incompatible metadata before payload IO.
// The caller owns the underlying reader, and must close it to unblock a
// blocked network read on cancellation.
func ReceiveTransfer(ctx context.Context, parent string, src io.Reader, validate func([]byte) (int64, error)) (*Received, error) {
	if err := checkDir(parent, true); err != nil {
		return nil, err
	}
	h := sha256.New()
	raw := cancelReader{ctx, src}
	in := io.TeeReader(raw, h)
	marker := make([]byte, len(transferMagic))
	if _, err := io.ReadFull(in, marker); err != nil || string(marker) != transferMagic {
		return nil, errors.New("不兼容或截断的迁移数据")
	}
	var length uint32
	if err := binary.Read(in, binary.BigEndian, &length); err != nil || length == 0 || length > maxMetadata {
		return nil, errors.New("迁移元数据长度无效")
	}
	metadata := make([]byte, length)
	if _, err := io.ReadFull(in, metadata); err != nil {
		return nil, err
	}
	if err := metadataOK(metadata); err != nil {
		return nil, err
	}
	capacity, err := validate(metadata)
	if err != nil {
		return nil, err
	}
	if capacity < 2<<30 || capacity > 256<<30 {
		return nil, errors.New("迁移磁盘规格无效")
	}
	tmp, err := os.MkdirTemp(parent, ".receive-")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(tmp)
		}
	}()
	for _, item := range transferFiles {
		var n int64
		if e := binary.Read(in, binary.BigEndian, &n); e != nil {
			return nil, e
		}
		if !validSize(item.name, item.limit, n, capacity) {
			return nil, fmt.Errorf("invalid frame length: %s", item.name)
		}
		if n == 0 {
			continue
		}
		if item.name == disk {
			var st syscall.Statfs_t
			if syscall.Statfs(tmp, &st) != nil || uint64(st.Bavail)*uint64(st.Bsize) < uint64(n)+(32<<20) {
				return nil, errors.New("迁移可用空间不足")
			}
		}
		if e := receiveFile(filepath.Join(tmp, item.name), in, n); e != nil {
			return nil, e
		}
	}
	end := make([]byte, len(transferEnd))
	if _, err = io.ReadFull(in, end); err != nil || string(end) != transferEnd {
		return nil, errors.New("迁移结束标记无效")
	}
	var digest [sha256.Size]byte
	if _, err = io.ReadFull(raw, digest[:]); err != nil || !bytes.Equal(digest[:], h.Sum(nil)) {
		return nil, errors.New("迁移内容校验失败")
	}
	if _, err = io.ReadFull(raw, end[:1]); err != io.EOF {
		return nil, errors.New("迁移结束后有额外数据或异常断开")
	}
	path := filepath.Join(tmp, disk)
	if err = checkTransferDisk(path, "", capacity); err != nil {
		return nil, err
	}
	if err = standalone(ctx, path); err != nil {
		return nil, err
	}
	if _, err = qemu(ctx, "check", "-q", "-f", "qcow2", path); err != nil {
		return nil, err
	}
	keep = true
	return &Received{tmp}, nil
}

func receiveFile(path string, in io.Reader, n int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = io.CopyN(f, in, n); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

// Publish returns true once the exclusive rename took place, even if the
// subsequent parent-directory sync reports a durability error.
func (t *Received) Publish(ctx context.Context, dst string, metadata []byte, oldPort, newPort int) (bool, error) {
	parent := filepath.Dir(t.dir)
	if t.dir == "" || filepath.Clean(dst) != dst || filepath.Dir(dst) != parent || filepath.Base(dst)[0] == '.' {
		return false, errors.New("无效的迁移目标")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := checkDir(parent, true); err != nil {
		return false, err
	}
	if err := checkDir(t.dir, true); err != nil {
		return false, err
	}
	if err := metadataOK(metadata); err != nil {
		return false, err
	}
	if err := moveKnownHosts(t.dir, oldPort, newPort); err != nil {
		return false, err
	}
	if err := save(filepath.Join(t.dir, "instance.json"), metadata); err != nil {
		return false, err
	}
	if err := syncDir(t.dir); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := noReplace(t.dir, dst); err != nil {
		return false, err
	}
	t.dir = ""
	return true, syncDir(parent)
}
