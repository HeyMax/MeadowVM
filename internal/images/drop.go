package images

// The drop drive is an unbootable MBR disk with one FAT32 LBA partition.
// The only guest-visible objects are names from the validated flat manifest.
// Neither filenames nor data from the reader are ever interpreted as host paths.
import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type DropFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

const (
	dropMaxBytes int64 = 2 << 30
	dropSector         = 512
	dropStart          = 2048
	dropReserved       = 32
	dropLabel          = "MEADOWDROP " // 11 bytes, space-padded
	dropEnd            = 0x0fffffff
)

func dropNameOK(name string) bool {
	if name == "" || len(name) > 3*255 || !utf8.ValidString(name) || strings.TrimSpace(name) != name ||
		strings.HasSuffix(name, ".") || strings.ContainsAny(name, "<>:\"/\\|?*") || strings.EqualFold(name, "autorun.inf") {
		return false
	}
	units := 0
	for _, r := range name {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) ||
			r&0xffff >= 0xfffe || r >= 0xfdd0 && r <= 0xfdef {
			return false
		}
		units += utf16.RuneLen(r)
	}
	if units > 255 {
		return false
	}
	stem, ext, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimSpace(stem))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CLOCK$", "CONIN$", "CONOUT$":
		return false
	case "AUTORUN":
		if dropSameName(strings.TrimSpace(ext), "inf") {
			return false
		}
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return false
		}
	}
	return true
}

// ValidateDrop accepts zero-length files, including a whole drive of them.
func ValidateDrop(files []DropFile) error {
	if len(files) == 0 || len(files) > 32 {
		return errors.New("每次请选择 1–32 个文件")
	}
	var total int64
	for i, f := range files {
		if !dropNameOK(f.Name) {
			return fmt.Errorf("第 %d 个文件名不能用于 Windows 或 Linux 文件盘，请重命名", i+1)
		}
		for _, prev := range files[:i] {
			if dropSameName(prev.Name, f.Name) {
				return fmt.Errorf("第 %d 个文件与之前的文件重名，请重命名", i+1)
			}
		}
		if f.Size < 0 || f.Size > dropMaxBytes-total {
			return errors.New("文件大小无效或总大小超过 2 GiB")
		}
		total += f.Size
	}
	return nil
}

func dropSameName(a, b string) bool {
	return strings.EqualFold(a, b) || strings.ToUpper(a) == strings.ToUpper(b)
}

// Generate short names independently of UTF-16 names. Reserve every visible
// name up front so a later file cannot shadow a generated 8.3 alias.
func dropAlias(files []DropFile, index *int, name string) string {
	ext := ""
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		raw := strings.ToUpper(name[dot+1:])
		if len(raw) <= 3 && strings.IndexFunc(raw, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') }) < 0 {
			ext = raw
		}
	}
next:
	for {
		(*index)++
		stem := fmt.Sprintf("MD%06d", *index)
		visible := stem
		if ext != "" {
			visible += "." + ext
		}
		for _, file := range files {
			if dropSameName(file.Name, visible) {
				continue next
			}
		}
		return fmt.Sprintf("%s%-3s", stem, ext)
	}
}

type dropEntry struct {
	name         []uint16
	alias        string
	start, count int
	size         int64
}

type dropLayout struct {
	spc, fatSectors, clusters, dirClusters, used int
	entries                                      []dropEntry
}

func dropDivide(n, d int64) int { return int((n + d - 1) / d) }
func newDropLayout(files []DropFile) dropLayout {
	var bytes int64
	for _, f := range files {
		bytes += f.Size
	}
	// Small payloads use 512-byte clusters. Bound the largest allocation
	// table to about 2 MiB at the 2 GiB payload limit.
	d := dropLayout{spc: 1}
	for bytes > int64(d.spc)*(256<<20) {
		d.spc *= 2
	}
	slots, alias := 2, 0 // label, end-of-directory sentinel
	for _, f := range files {
		e := dropEntry{name: utf16.Encode([]rune(f.Name)), alias: dropAlias(files, &alias, f.Name), size: f.Size, count: dropDivide(f.Size, int64(d.spc*dropSector))}
		slots += 1 + (len(e.name)+12)/13
		d.entries = append(d.entries, e)
	}
	d.dirClusters = dropDivide(int64(slots*32), int64(d.spc*dropSector))
	d.used = d.dirClusters
	for i := range d.entries {
		e := &d.entries[i]
		if e.count != 0 {
			e.start = 2 + d.used
			d.used += e.count
		}
	}
	// Keep well away from the ambiguous FAT16/FAT32 classification boundary.
	d.clusters = max(67584, d.used+64)
	d.fatSectors = dropDivide(int64(d.clusters+2)*4, dropSector)
	return d
}

func (d dropLayout) sectors() int { return dropReserved + 2*d.fatSectors + d.clusters*d.spc }
func (d dropLayout) offset(cluster int) int64 {
	return int64(dropStart+dropReserved+2*d.fatSectors+(cluster-2)*d.spc) * dropSector
}

func dropCHS(b []byte, lba int) {
	cylinder := lba / (255 * 63)
	if cylinder > 1023 {
		b[0], b[1], b[2] = 254, 255, 255
		return
	}
	b[0] = byte((lba / 63) % 255)
	b[1] = byte(lba%63+1) | byte((cylinder>>8)<<6)
	b[2] = byte(cylinder)
}

func (d dropLayout) headers() ([]byte, []byte, error) {
	var serial [8]byte
	if _, e := rand.Read(serial[:]); e != nil {
		return nil, nil, e
	}
	le := binary.LittleEndian
	mbr, boot := make([]byte, dropSector), make([]byte, dropReserved*dropSector)
	copy(mbr[440:], serial[:4])
	part := mbr[446:462]
	dropCHS(part[1:4], dropStart)
	part[4] = 0x0c
	dropCHS(part[5:8], dropStart+d.sectors()-1)
	le.PutUint32(part[8:], dropStart)
	le.PutUint32(part[12:], uint32(d.sectors()))
	le.PutUint16(mbr[510:], 0xaa55)
	copy(boot, "\xeb\x58\x90MSWIN4.1")
	le.PutUint16(boot[11:], dropSector)
	boot[13] = byte(d.spc)
	le.PutUint16(boot[14:], dropReserved)
	boot[16], boot[21] = 2, 0xf8
	le.PutUint16(boot[24:], 63)
	le.PutUint16(boot[26:], 255)
	le.PutUint32(boot[28:], dropStart)
	le.PutUint32(boot[32:], uint32(d.sectors()))
	le.PutUint32(boot[36:], uint32(d.fatSectors))
	le.PutUint32(boot[44:], 2)
	le.PutUint16(boot[48:], 1)
	le.PutUint16(boot[50:], 6)
	boot[64], boot[66] = 0x80, 0x29
	copy(boot[67:], serial[4:])
	copy(boot[71:], dropLabel)
	copy(boot[82:], "FAT32   ")
	le.PutUint16(boot[510:], 0xaa55)
	info := boot[dropSector : 2*dropSector]
	le.PutUint32(info, 0x41615252)
	le.PutUint32(info[484:], 0x61417272)
	le.PutUint32(info[488:], uint32(d.clusters-d.used))
	le.PutUint32(info[492:], uint32(2+d.used))
	le.PutUint32(info[508:], 0xaa550000)
	le.PutUint16(boot[3*dropSector-2:], 0xaa55)
	copy(boot[6*dropSector:9*dropSector], boot[:3*dropSector])
	return mbr, boot, nil
}

func (d dropLayout) table() []byte {
	fat := make([]byte, d.fatSectors*dropSector)
	put := func(i, val int) { binary.LittleEndian.PutUint32(fat[4*i:], uint32(val)) }
	put(0, 0x0ffffff8)
	put(1, dropEnd)
	chain := func(start, count int) {
		if count == 0 {
			return
		}
		for i := start; i < start+count-1; i++ {
			put(i, i+1)
		}
		put(start+count-1, dropEnd)
	}
	chain(2, d.dirClusters)
	for _, e := range d.entries {
		chain(e.start, e.count)
	}
	return fat
}

func dropLFN(dst []byte, e dropEntry) int {
	var sum byte
	for i := range e.alias {
		sum = (sum>>1 | sum<<7) + e.alias[i]
	}
	n := (len(e.name) + 12) / 13
	for i := n; i > 0; i-- {
		slot := dst[(n-i)*32:]
		slot[0] = byte(i)
		if i == n {
			slot[0] |= 0x40
		}
		slot[11], slot[13] = 0x0f, sum
		for j, at := range [...]int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} {
			index := (i-1)*13 + j
			code := uint16(0xffff)
			if index < len(e.name) {
				code = e.name[index]
			} else if index == len(e.name) {
				code = 0
			}
			binary.LittleEndian.PutUint16(slot[at:], code)
		}
	}
	return n * 32
}

func (d dropLayout) directory() []byte {
	data := make([]byte, d.dirClusters*d.spc*dropSector)
	copy(data, dropLabel)
	data[11] = 0x08
	pos := 32
	le := binary.LittleEndian
	now := time.Now()
	date := uint16((now.Year()-1980)<<9 | int(now.Month())<<5 | now.Day())
	clock := uint16(now.Hour()<<11 | now.Minute()<<5 | now.Second()/2)
	for _, e := range d.entries {
		pos += dropLFN(data[pos:], e)
		b := data[pos : pos+32]
		copy(b, e.alias)
		b[11] = 0x21 // ARCHIVE | READ_ONLY
		le.PutUint16(b[14:], clock)
		le.PutUint16(b[16:], date)
		le.PutUint16(b[18:], date)
		le.PutUint16(b[20:], uint16(e.start>>16))
		le.PutUint16(b[22:], clock)
		le.PutUint16(b[24:], date)
		le.PutUint16(b[26:], uint16(e.start))
		le.PutUint32(b[28:], uint32(e.size))
		pos += 32
	}
	return data
}

// WriteDrop writes exactly one manifest's concatenated bytes followed by EOF.
// dst must be a new private temporary file. The caller owns both streams and
// must publish only on success, then attach the disk explicitly read-only.
func WriteDrop(ctx context.Context, dst *os.File, files []DropFile, src io.Reader) (err error) {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := ValidateDrop(files); e != nil {
		return e
	}
	if dst == nil || src == nil {
		return errors.New("缺少文件盘数据或临时文件")
	}
	st, e := dst.Stat()
	if e != nil {
		return e
	}
	path, e := os.Lstat(dst.Name())
	if e != nil {
		return e
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Size() != 0 || st.Mode().Perm() != 0600 || owner.Nlink != 1 || owner.Uid != uint32(os.Geteuid()) || !os.SameFile(st, path) {
		return errors.New("文件盘必须写入全新的私有临时文件")
	}
	defer func() {
		if err != nil {
			_ = dst.Truncate(0)
		}
	}()
	d := newDropLayout(files)
	mbr, boot, e := d.headers()
	if e != nil {
		return e
	}
	buf := make([]byte, 128<<10)
	eof := false
	for _, f := range d.entries {
		if eof && f.size > 0 {
			return io.ErrUnexpectedEOF
		}
		offset := d.offset(f.start)
		for left := f.size; left > 0; {
			if e = ctx.Err(); e != nil {
				return e
			}
			n, readErr := src.Read(buf[:min(left, int64(len(buf)))])
			if n > 0 {
				if _, e = dst.WriteAt(buf[:n], offset); e != nil {
					return e
				}
				offset += int64(n)
				left -= int64(n)
			}
			if readErr != nil {
				if readErr != io.EOF {
					return readErr
				}
				eof = true
				if left > 0 {
					return io.ErrUnexpectedEOF
				}
			} else if n == 0 {
				return io.ErrNoProgress
			}
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if !eof {
		n, e := src.Read(buf[:1])
		if n != 0 {
			return errors.New("文件内容超出清单长度")
		}
		if e == nil {
			return io.ErrNoProgress
		}
		if e != io.EOF {
			return e
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// Only materialize the metadata and user bytes. The end of the partition,
	// alignment gaps and partially filled data clusters stay sparse.
	if e = dst.Truncate(int64(dropStart+d.sectors()) * dropSector); e != nil {
		return e
	}
	if _, e = dst.WriteAt(boot, dropStart*dropSector); e != nil {
		return e
	}
	table := d.table()
	for i := 0; i < 2; i++ {
		if _, e = dst.WriteAt(table, int64(dropStart+dropReserved+i*d.fatSectors)*dropSector); e != nil {
			return e
		}
	}
	if _, e = dst.WriteAt(d.directory(), d.offset(2)); e != nil {
		return e
	}
	if _, e = dst.WriteAt(mbr, 0); e != nil {
		return e
	}
	if e = dst.Chmod(0400); e != nil {
		return e
	}
	if e = dst.Sync(); e != nil {
		return e
	}
	final, e := os.Lstat(dst.Name())
	if e != nil {
		return e
	}
	if !os.SameFile(st, final) || final.Sys().(*syscall.Stat_t).Nlink != 1 || final.Mode().Perm() != 0400 || final.Size() != int64(dropStart+d.sectors())*dropSector {
		return errors.New("写入期间临时文件发生变化")
	}
	return ctx.Err()
}
