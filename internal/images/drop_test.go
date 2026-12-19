package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"
)

func TestDropNames(t *testing.T) {
	for _, s := range []string{"", ".", "..", "../file", "foo/bar", "foo\\bar", "D:\\file", "data:stream", "x.", " x", "x ", "a*", "a?", "a\"", "<>", "a|b", "NUL", "nul.abc", "com1.log", "com9", "lpt³.foo", "PRN .txt", "aux", "CONIN$", "CONOUT$.log", "clock$", "autorun.inf", "AutoRun.InF", "AUTORUN.ıNF", "bad\ufffd", "autorun .inf", "a\x00", "a\tb", "a\nb", "x\u202ey", "x\u2069y", "\ufefffoo", string([]byte{0xff}), strings.Repeat("\U00020bb7", 128)} {
		if ValidateDrop([]DropFile{{s, 0}}) == nil {
			t.Errorf("accepted unsafe name %q", s)
		}
	}
	for _, batch := range [][]DropFile{nil, {{"a", 0}, {"A", 1}}, {{"中A", 2}, {"中a", 2}}, {{"file", -1}}, {{"a", 2 << 30}, {"b", 1}}, {{"x", 1 << 62}}, make([]DropFile, 33)} {
		if ValidateDrop(batch) == nil {
			t.Errorf("accepted invalid manifest: %v", batch)
		}
	}
	if err := ValidateDrop([]DropFile{{".hidden", 0}, {"A中b文件.txt", 2 << 30}, {strings.Repeat("文", 255), 0}}); err != nil {
		t.Fatal(err)
	}
}

func newDropTemp(t *testing.T) *os.File {
	t.Helper()
	f, e := os.CreateTemp(t.TempDir(), "drop-*")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func dropRead(t *testing.T, f *os.File, off int64, count int) []byte {
	t.Helper()
	b := make([]byte, count)
	if _, e := f.ReadAt(b, off); e != nil {
		t.Fatal(e)
	}
	return b
}

// Independent reader walks BPB, FAT chains and VFAT records. Never uses
// writer offsets, cluster assignments, checksums or alias generation.
func readDropRoot(t *testing.T, f *os.File) map[string][]byte {
	t.Helper()
	u16 := func(b []byte) int { return int(binary.LittleEndian.Uint16(b)) }
	u32 := func(b []byte) int { return int(binary.LittleEndian.Uint32(b)) }
	mbr := dropRead(t, f, 0, 512)
	if mbr[450] != 12 || u16(mbr[510:]) != 0xaa55 {
		t.Fatal("MBR")
	}
	start, length := u32(mbr[454:]), u32(mbr[458:])
	if start != 2048 {
		t.Fatal("unexpected partition start")
	}
	st, e := f.Stat()
	if e != nil || st.Size() != int64(start+length)*512 || st.Mode().Perm() != 0400 {
		t.Fatal("disk size/permissions")
	}
	sectors := func(lba, n int) []byte { return dropRead(t, f, int64(start+lba)*512, n*512) }
	boot := sectors(0, 1)
	if u16(boot[11:]) != 512 || u32(boot[28:]) != start || u32(boot[32:]) != length || boot[16] != 2 || string(boot[71:82]) != "MEADOWDROP " || string(boot[82:90]) != "FAT32   " || u16(boot[510:]) != 0xaa55 || !bytes.Equal(boot, sectors(u16(boot[50:]), 1)) {
		t.Fatal("bad FAT32 boot sector")
	}
	spc, table, tableLength := int(boot[13]), u16(boot[14:]), u32(boot[36:])
	fat := sectors(table, tableLength)
	if !bytes.Equal(fat, sectors(table+tableLength, tableLength)) {
		t.Fatal("FATs differ")
	}
	first := table + 2*tableLength
	count := (length - first) / spc
	if count < 65525 || len(fat)/4 < count+2 {
		t.Fatal("wrong cluster count")
	}
	visited := make(map[int]bool)
	chain := func(cluster int) []byte {
		var b []byte
		for cluster < 0x0ffffff8 {
			if cluster < 2 || cluster >= count+2 || visited[cluster] {
				t.Fatal("invalid/cross-linked FAT chain")
			}
			visited[cluster] = true
			b = append(b, sectors(first+(cluster-2)*spc, spc)...)
			cluster = u32(fat[cluster*4:]) & 0x0fffffff
		}
		return b
	}
	root := chain(u32(boot[44:]))
	if string(root[:11]) != "MEADOWDROP " || root[11] != 8 {
		t.Fatal("invalid volume label")
	}
	files := map[string][]byte{}
	aliases := map[string]bool{}
	var name []uint16
	var seq int
	var sum byte
	for p := 32; p < len(root) && root[p] != 0; p += 32 {
		slot := root[p : p+32]
		if slot[11] == 15 {
			if slot[0]&0x40 != 0 {
				if len(name) != 0 || seq != 0 {
					t.Fatal("broken LFN sequence")
				}
				seq = int(slot[0] & 0x3f)
				sum = slot[13]
				name = make([]uint16, seq*13)
			}
			if seq < 1 || int(slot[0]&0x3f) != seq || slot[13] != sum || u16(slot[26:]) != 0 {
				t.Fatal("LFN order")
			}
			seq--
			raw := bytes.Join([][]byte{slot[1:11], slot[14:26], slot[28:32]}, nil)
			for i := 0; i < 13; i++ {
				name[seq*13+i] = uint16(u16(raw[2*i:]))
			}
			continue
		}
		if slot[11] != 0x21 || seq != 0 || len(name) == 0 {
			t.Fatal("expected read-only regular file")
		}
		var crc uint16
		for _, v := range slot[:11] {
			crc = (((crc & 1) * 128) + (crc / 2) + uint16(v)) % 256
		}
		if byte(crc) != sum {
			t.Fatal("short alias checksum")
		}
		alias := strings.TrimSpace(string(slot[:8]))
		if ext := strings.TrimSpace(string(slot[8:11])); ext != "" {
			alias += "." + ext
		}
		if aliases[alias] || strings.EqualFold(alias, "autorun.inf") {
			t.Fatal("ambiguous alias", alias)
		}
		aliases[alias] = true
		for i, v := range name {
			if v == 0 {
				for _, pad := range name[i+1:] {
					if pad != 0xffff {
						t.Fatal("bad LFN padding")
					}
				}
				name = name[:i]
				break
			}
		}
		visible := string(utf16.Decode(name))
		name = nil
		size := u32(slot[28:])
		head := u16(slot[20:])<<16 | u16(slot[26:])
		if (head == 0) != (size == 0) {
			t.Fatal("bad empty file allocation")
		}
		var data []byte
		if head != 0 {
			data = chain(head)
		}
		if size > len(data) || len(data)-size >= spc*512 || !bytes.Equal(data[size:], make([]byte, len(data)-size)) {
			t.Fatal("allocation mismatch")
		}
		files[visible] = data[:size]
	}
	for filename := range files {
		if aliases[strings.ToUpper(filename)] {
			t.Fatal("short name shadows a visible file")
		}
	}
	info := sectors(u16(boot[48:]), 1)
	if u32(info) != 0x41615252 || u32(info[484:]) != 0x61417272 || u32(info[488:]) != count-len(visited) || u32(info[508:]) != 0xaa550000 {
		t.Fatal("bad free space information")
	}
	return files
}

func TestDropInteroperability(t *testing.T) {
	f := newDropTemp(t)
	files := []DropFile{{"混合 Mixed 大小写.txt", 0}, {"MD000001.TXT", 513}, {"带 空格.zh", 512}, {"A name 13.txt", 13}, {"123456789012\U00020bb7.txt", 42}, {".hidden", 0}, {"Empty file.ZIP", 0}, {"Test.Game.Build.ZIP", 265001}}
	for len(files) < 32 {
		files = append(files, DropFile{fmt.Sprintf("%02d-", len(files)) + strings.Repeat("长", 252), 0})
	}
	var src bytes.Buffer
	want := map[string][]byte{}
	for i, v := range files {
		b := bytes.Repeat([]byte{byte(42 + i)}, int(v.Size))
		src.Write(b)
		want[v.Name] = b
	}
	if err := WriteDrop(context.Background(), f, files, &src); err != nil {
		t.Fatal(err)
	}
	got := readDropRoot(t, f)
	if len(got) != len(files) {
		t.Fatal(len(got))
	}
	for n, data := range want {
		if b, ok := got[n]; !ok || !bytes.Equal(b, data) {
			t.Fatalf("failed to recover %q", n)
		}
	}
	t.Run("mtools-extract", func(t *testing.T) {
		bin, err := exec.LookPath("mcopy")
		if err != nil {
			t.Skip("mtools not installed")
		}
		dst := filepath.Join(t.TempDir(), "payload")
		const name = "Test.Game.Build.ZIP"
		if b, err := exec.Command(bin, "-i", f.Name()+"@@1048576", "::/"+name, dst).CombinedOutput(); err != nil {
			t.Fatalf("mcopy: %v: %s", err, b)
		}
		b, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(b, want[name]) {
			t.Fatal("mtools extraction mismatch")
		}
	})
	t.Run("host-fsck", func(t *testing.T) {
		bin, args := "/sbin/fsck_msdos", []string{"-n"}
		if _, e := os.Stat(bin); e != nil {
			var err error
			bin, err = exec.LookPath("fsck.fat")
			if err != nil {
				t.Skip("no offline FAT checker")
			}
		}
		partition := filepath.Join(t.TempDir(), "partition.img")
		out, e := os.Create(partition)
		if e != nil {
			t.Fatal(e)
		}
		st, e := f.Stat()
		if e != nil {
			t.Fatal(e)
		}
		_, e = io.Copy(out, io.NewSectionReader(f, 1<<20, st.Size()-(1<<20)))
		if e != nil {
			t.Fatal(e)
		}
		if e = out.Close(); e != nil {
			t.Fatal(e)
		}
		output, e := exec.Command(bin, append(args, partition)...).CombinedOutput()
		if e != nil {
			t.Fatalf("%s: %v\n%s", bin, e, output)
		}
		t.Logf("%s\n%s", bin, output)
	})
}

type dropFinalRead struct{ used bool }

func (r *dropFinalRead) Read(b []byte) (int, error) {
	if r.used {
		return 0, errors.New("read after declared EOF")
	}
	r.used = true
	return copy(b, "xyz"), io.EOF
}

func TestDropFinalRead(t *testing.T) {
	f := newDropTemp(t)
	if err := WriteDrop(context.Background(), f, []DropFile{{"a", 3}, {"b", 0}}, &dropFinalRead{}); err != nil {
		t.Fatal(err)
	}
	if got := readDropRoot(t, f); string(got["a"]) != "xyz" || len(got) != 2 {
		t.Fatal("final payload missing")
	}
}

type interruptedDrop struct{ cancel context.CancelFunc }

func (r interruptedDrop) Read(b []byte) (int, error) { r.cancel(); return copy(b, "x"), nil }
func TestDropFailure(t *testing.T) {
	files := []DropFile{{"empty", 0}, {"A", 3}, {"B", 2}}
	for _, s := range []string{"", "a", "abc", "abcd", "abcdef"} {
		f := newDropTemp(t)
		if e := WriteDrop(context.Background(), f, files, strings.NewReader(s)); e == nil {
			t.Fatalf("accepted wrong length %d", len(s))
		}
		if st, e := f.Stat(); e != nil || st.Size() != 0 {
			t.Fatal("partial disk escaped")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newDropTemp(t)
	if e := WriteDrop(ctx, f, files, interruptedDrop{cancel}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := f.WriteString("keep"); e != nil {
		t.Fatal(e)
	}
	if e := WriteDrop(context.Background(), f, files, strings.NewReader("abcde")); e == nil || string(dropRead(t, f, 0, 4)) != "keep" {
		t.Fatal("overwrote existing file")
	}
	fresh := newDropTemp(t)
	if err := os.Link(fresh.Name(), fresh.Name()+".alias"); err != nil {
		t.Fatal(err)
	}
	if e := WriteDrop(context.Background(), fresh, files, strings.NewReader("abcde")); e == nil {
		t.Fatal("hard link")
	}
}

func TestDropEmptyAndLimits(t *testing.T) {
	f := newDropTemp(t)
	if e := WriteDrop(context.Background(), f, []DropFile{{"empty", 0}}, strings.NewReader("")); e != nil {
		t.Fatal(e)
	}
	if got := readDropRoot(t, f); len(got) != 1 || len(got["empty"]) != 0 {
		t.Fatal("empty file lost")
	}
	st, e := f.Stat()
	if e != nil || st.Sys().(*syscall.Stat_t).Blocks*512 > 4<<20 {
		t.Fatal("empty disk was preallocated")
	}
	layout := newDropLayout([]DropFile{{"big", 2 << 30}})
	if len(layout.table()) > 3<<20 || layout.entries[0].count != 524288 || layout.spc != 8 {
		t.Fatal("unbounded FAT or incorrect 2 GiB geometry")
	}
}
