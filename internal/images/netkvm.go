package images

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// From the signed Windows 11 ARM64 NetKVM set, virtio-win 0.1.302-1.
// The generated disc is byte-identical to scripts/windows-netkvm.py.
// Only the five fixed ranges are downloaded. No driver ships with MeadowVM.
const NetKVMHash = "59aeb6a680cb7ffce6319aa76f0379cf57870b6f7b99695aa179f5fd46f5b5e3"
const NetKVMSource = "https://fedorapeople.org/groups/virt/virtio-win/direct-downloads/archive-virtio/virtio-win-0.1.302-1/virtio-win-0.1.302.iso"

type driverPart struct {
	name         string
	offset, size int
	digest       string
}

var networkFiles = []driverPart{
	{"LICENSE.TXT", 40425472, 1598, "accd84cb35eff899d619ff40e6fea8074305cdf0e7191db71a5d9c3a015e3b02"},
	{"NETKVM.CAT", 488486912, 12496, "c5fa8b6790e9c0dac8fd8848c617292230ecaba29a03cf1ad25bdf243970a722"},
	{"NETKVM.INF", 488501248, 18828, "4b56c2e399c5b1943a1e8bae5b4907ca06ebc76053df5cfdc628bcf68fa371fd"},
	{"NETKVM.SYS", 490287104, 200344, "118e6c7cad6f09b406f2b58dc9592ccbe1e803e751e5577b66ac180dbeacaabb"},
	{"NETKVMP.EXE", 504950784, 266904, "6abd66a785e0edd00ce91c09b207d3e67f5567d32cadd44c7d3363a9b1381a37"},
}

func DriverDisc(ctx context.Context) ([]byte, error) {
	c := &http.Client{Timeout: 22 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return driverDisc(ctx, c)
}

func driverDisc(ctx context.Context, c *http.Client) ([]byte, error) {
	var files [][]byte
	for _, part := range networkFiles {
		var data []byte
		for len(data) < part.size {
			start := part.offset + len(data)
			n := min(part.size-len(data), 256<<10)
			end := start + n - 1
			req, e := http.NewRequestWithContext(ctx, "GET", NetKVMSource, nil)
			if e != nil {
				return nil, e
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
			req.Header.Set("Accept-Encoding", "identity")
			res, e := c.Do(req)
			if e != nil {
				return nil, errors.New("暂时无法连接 Fedora 官方驱动源，请重试")
			}
			if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/877373440", start, end) {
				res.Body.Close()
				return nil, errors.New("官方镜像未返回指定版本的文件范围，未导入驱动")
			}
			block, e := io.ReadAll(io.LimitReader(res.Body, int64(n+1)))
			res.Body.Close()
			if e != nil || len(block) != n {
				return nil, errors.New("驱动数据不完整")
			}
			data = append(data, block...)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != part.digest {
			return nil, fmt.Errorf("%s 的 SHA-256 与固定版本不符", part.name)
		}
		files = append(files, data)
	}
	disc := networkISO(files)
	if fmt.Sprintf("%x", sha256.Sum256(disc)) != NetKVMHash {
		return nil, errors.New("驱动光盘整体验证未通过")
	}
	return disc, nil
}

func networkISO(files [][]byte) []byte {
	const sector = 2048
	out := make([]byte, 21*sector, 600<<10)
	le, be := binary.LittleEndian, binary.BigEndian
	both16 := func(b []byte, n uint16) { le.PutUint16(b, n); be.PutUint16(b[2:], n) }
	both32 := func(b []byte, n int) { le.PutUint32(b, uint32(n)); be.PutUint32(b[4:], uint32(n)) }
	record := func(dst []byte, name string, start, size int, folder bool) int {
		length := (34 + len(name)) &^ 1
		dst[0] = byte(length)
		both32(dst[2:], start)
		both32(dst[10:], size)
		copy(dst[18:], []byte{126, 8, 27, 23, 50, 52, 0})
		if folder {
			dst[25] = 2
		}
		both16(dst[28:], 1)
		dst[32] = byte(len(name))
		copy(dst[33:], name)
		return length
	}
	directory := out[20*sector:]
	pos := record(directory, "\x00", 20, sector, true)
	pos += record(directory[pos:], "\x01", 20, sector, true)
	for i, payload := range files {
		pos += record(directory[pos:], networkFiles[i].name+";1", len(out)/sector, len(payload), false)
		out = append(out, payload...)
		out = append(out, make([]byte, (-len(out))&(sector-1))...)
	}
	out = append(out, make([]byte, 16*sector)...)
	v := out[16*sector : 17*sector]
	copy(v, "\x01CD001\x01")
	copy(v[8:], strings.Repeat(" ", 64))
	copy(v[8:], "MEADOWVM")
	copy(v[40:], "NETKVMARM64")
	both32(v[80:], len(out)/sector)
	both16(v[120:], 1)
	both16(v[124:], 1)
	both16(v[128:], sector)
	both32(v[132:], 10)
	le.PutUint32(v[140:], 18)
	be.PutUint32(v[148:], 19)
	copy(v[156:190], directory[:34])
	copy(v[190:813], strings.Repeat(" ", 623))
	for _, p := range []int{813, 830, 847, 864} {
		stamp := "2026082723505200"
		if p == 847 {
			stamp = "0000000000000000"
		}
		copy(v[p:], stamp)
	}
	v[881] = 1
	copy(out[17*sector:], "\xffCD001\x01")
	for i, order := range []binary.ByteOrder{le, be} {
		table := out[(18+i)*sector:]
		table[0] = 1
		order.PutUint32(table[2:], 20)
		order.PutUint16(table[6:], 1)
	}
	return out
}
