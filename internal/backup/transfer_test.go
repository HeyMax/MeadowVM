package backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func transferWire(t *testing.T, image []byte) []byte {
	t.Helper()
	var frame bytes.Buffer
	frame.WriteString(transferMagic)
	if e := binary.Write(&frame, binary.BigEndian, uint32(len(sample))); e != nil {
		t.Fatal(e)
	}
	frame.Write(sample)
	for _, b := range [][]byte{[]byte("private"), []byte("public"), nil, []byte("seed"), image} {
		if e := binary.Write(&frame, binary.BigEndian, int64(len(b))); e != nil {
			t.Fatal(e)
		}
		frame.Write(b)
	}
	frame.WriteString(transferEnd)
	digest := sha256.Sum256(frame.Bytes())
	frame.Write(digest[:])
	return frame.Bytes()
}

func TestTransferFramingAndDisk(t *testing.T) {
	parent := mkdir(t, t.TempDir(), "private")
	accept := func(doc []byte) (int64, error) {
		if !bytes.Equal(doc, sample) {
			t.Fatal("unexpected metadata")
		}
		return 3 << 30, nil
	}
	be := binary.BigEndian
	b := make([]byte, 216)
	copy(b, []byte("QFI\xfb"))
	be.PutUint32(b[4:], 3)
	be.PutUint64(b[24:], 3<<30)
	reject := func(frame []byte) {
		t.Helper()
		stage, e := ReceiveTransfer(context.Background(), parent, bytes.NewReader(frame), accept)
		if e == nil || stage != nil {
			t.Fatal("accepted invalid stream")
		}
		if entries, e := os.ReadDir(parent); e != nil || len(entries) != 0 {
			t.Fatalf("leaked files: %v/%v", entries, e)
		}
	}
	// Re-sign each malformed disk, so it reaches the pre-qemu checks.
	for name, change := range map[string]func([]byte){
		"snapshot":       func(d []byte) { be.PutUint32(d[60:], 1) },
		"external-data":  func(d []byte) { be.PutUint64(d[72:], 4) },
		"dirty":          func(d []byte) { be.PutUint64(d[72:], 1) },
		"crypt":          func(d []byte) { be.PutUint32(d[32:], 1) },
		"protocol":       func(d []byte) { be.PutUint64(d[8:], 120); be.PutUint32(d[16:], 10); copy(d[120:], "nbd:remote") },
		"wrong-capacity": func(d []byte) { be.PutUint64(d[24:], 10<<30) },
		"bad-format":     func(d []byte) { d[0] = 'a' },
	} {
		t.Run(name, func(t *testing.T) { bad := bytes.Clone(b); change(bad); reject(transferWire(t, bad)) })
	}
	frame := transferWire(t, b)
	offset := len(transferMagic) + 4 + len(sample)
	for _, off := range []int{0, len(transferMagic), offset, offset + 8 + 7, offset + 8 + 7 + 8 + 6, len(frame) - sha256.Size - 1, len(frame) - 1} {
		bad := bytes.Clone(frame)
		bad[off] ^= 0xff
		reject(bad)
	}
	for _, cut := range []int{1, offset - 1, offset + 8, offset + 13, len(frame) - sha256.Size - 1, len(frame) - 1} {
		reject(frame[:cut])
	}
	reject(append(frame, 1))
	symlink := filepath.Join(filepath.Dir(parent), "link")
	if err := os.Symlink(parent, symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := ReceiveTransfer(context.Background(), symlink, bytes.NewReader(frame), accept); err == nil {
		t.Fatal("unsafe staging parent")
	}
}

func TestTransferUntrustedSource(t *testing.T) {
	root, src, _, _ := fixture(t, false)
	path := filepath.Join(src, disk)
	base := filepath.Join(root, "base.qcow2")
	// Replace only this test fixture's disk with an empty and valid overlay.
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	command(t, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", base, path, "3G")
	if e := CheckTransferSource(src, base, 3<<30); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"", base + "-other", "/tmp/unrelated.qcow2"} {
		if e := CheckTransferSource(src, bad, 3<<30); e == nil {
			t.Fatal("wrong base allowed")
		}
	}
	alias := filepath.Join(root, "link")
	if e := os.Symlink(src, alias); e != nil {
		t.Fatal(e)
	}
	if e := CheckTransferSource(alias, base, 3<<30); e == nil {
		t.Fatal("source link")
	}
	key := filepath.Join(src, "id_ed25519")
	if e := os.Remove(key); e != nil {
		t.Fatal(e)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if e := link(base, key); e != nil {
			t.Fatal(e)
		}
		if e := CheckTransferSource(src, base, 3<<30); e == nil {
			t.Fatal("key alias")
		}
		if e := os.Remove(key); e != nil {
			t.Fatal(e)
		}
	}
}

func TestTransferKnownHosts(t *testing.T) {
	parent := mkdir(t, t.TempDir(), "private")
	hosts := filepath.Join(parent, "known_hosts")
	salt := bytes.Repeat([]byte{1}, sha1.Size)
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte("[127.0.0.1]:51234"))
	name := "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	write(t, hosts, []byte("# old comment\n"+name+" ssh-ed25519 key-for-guest\n[127.0.0.1]:50222 ssh-ed25519 stale-key\n"))
	if e := moveKnownHosts(parent, 51234, 50222); e != nil {
		t.Fatal(e)
	}
	if got := string(read(t, hosts)); got != "[127.0.0.1]:50222 ssh-ed25519 key-for-guest\n" {
		t.Fatal("identity not preserved")
	}
	if e := moveKnownHosts(parent, 50222, 50222); e == nil {
		t.Fatal("same port accepted")
	}
}

func TestTransferAtomicPublication(t *testing.T) {
	root := mkdir(t, t.TempDir(), "private")
	staging := mkdir(t, root, ".receive-fixture")
	stage := Received{dir: staging}
	dst := mkdir(t, root, "v-0123456789ab")
	if ok, e := stage.Publish(context.Background(), dst, sample, 2048, 2049); ok || !errors.Is(e, os.ErrExist) {
		t.Fatalf("no-replace failed: %v %v", ok, e)
	}
	if e := stage.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Lstat(staging); !os.IsNotExist(e) {
		t.Fatal("leaked stage")
	}
	if entries, e := os.ReadDir(dst); e != nil || len(entries) != 0 {
		t.Fatal("replaced existing directory")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := (cancelReader{cancelled, bytes.NewReader(nil)}).Read(make([]byte, 1)); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := (cancelReader{context.Background(), emptyReader{}}).Read(make([]byte, 1)); e != io.ErrNoProgress {
		t.Fatal(e)
	}
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, nil }
