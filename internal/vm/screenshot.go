package vm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	goimage "image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxScreenshot = 32 << 20
const maxPixels = 16 << 20

// Screenshot obtains a single frame over a UUID-verified QMP connection.
// The caller cannot choose a QMP command, filename, display or image format.
func Screenshot(ctx context.Context, s Spec) ([]byte, error) {
	if !s.graphical() {
		return nil, errors.New("实例未启用图形控制台")
	}
	if err := validate(s); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(s.Dir); err != nil {
		return nil, err
	}
	if err := privateDir(s.Dir); err != nil {
		return nil, err
	}
	c, err := connect(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("图形会话不可用: %w", err)
	}
	defer c.Close()
	until := time.Now().Add(8 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	if err = c.SetDeadline(until); err != nil {
		return nil, err
	}
	var status struct{ Running bool }
	if err = c.execute("query-status", &status); err != nil {
		return nil, err
	}
	if !status.Running {
		return nil, errors.New("云主机尚未运行")
	}
	folder, err := os.MkdirTemp(s.Dir, ".frame-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(folder)
	path := filepath.Join(folder, "screen")
	defer os.Remove(path)
	args := map[string]string{"filename": path, "format": "png"}
	if err = c.dump(args); err != nil {
		// Older QEMU builds lack PNG support and only know the PPM default.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		delete(args, "format")
		if fallback := c.dump(args); fallback != nil {
			return nil, fmt.Errorf("截屏失败 (%v): %w", err, fallback)
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("截图文件类型异常")
	}
	return readFrame(f)
}

func (m *monitor) dump(args map[string]string) error {
	q := struct {
		Execute   string            `json:"execute"`
		Arguments map[string]string `json:"arguments"`
	}{"screendump", args}
	if err := json.NewEncoder(m).Encode(q); err != nil {
		return err
	}
	return m.receive(q.Execute, nil)
}

func readFrame(src io.Reader) ([]byte, error) {
	r := bufio.NewReader(src)
	prefix, err := r.Peek(8)
	if err != nil {
		return nil, err
	}
	if string(prefix) == "\x89PNG\r\n\x1a\n" {
		data, err := io.ReadAll(io.LimitReader(r, maxScreenshot+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxScreenshot {
			return nil, errors.New("PNG 超出 32 MiB 限制")
		}
		meta, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if !frameSize(meta.Width, meta.Height) {
			return nil, errors.New("截图尺寸超限")
		}
		return data, nil
	}
	// Parse the P6 / 8-bit format QEMU emits. Stop exactly at the end of
	// the header so leading whitespace bytes in the pixel data are kept.
	var fields []string
	for lines := 0; len(fields) < 4 && lines < 12; lines++ {
		b, err := r.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		line, _, _ := strings.Cut(string(b), "#")
		fields = append(fields, strings.Fields(line)...)
	}
	if len(fields) != 4 || fields[0] != "P6" || fields[3] != "255" {
		return nil, errors.New("不支持的 PPM 图像头")
	}
	width, _ := strconv.Atoi(fields[1])
	height, _ := strconv.Atoi(fields[2])
	if !frameSize(width, height) {
		return nil, errors.New("PPM 截图尺寸超限")
	}
	img := goimage.NewRGBA(goimage.Rect(0, 0, width, height))
	row := make([]byte, width*3)
	for y := 0; y < height; y++ {
		if _, err = io.ReadFull(r, row); err != nil {
			return nil, err
		}
		for x := 0; x < width; x++ {
			off := img.Stride*y + x*4
			copy(img.Pix[off:off+3], row[x*3:x*3+3])
			img.Pix[off+3] = 255
		}
	}
	buf := new(frameBuffer)
	if err = png.Encode(buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func frameSize(w, h int) bool { return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= maxPixels }

type frameBuffer struct{ bytes.Buffer }

func (b *frameBuffer) Write(p []byte) (int, error) {
	if len(p) > maxScreenshot-b.Len() {
		return 0, errors.New("PNG 超出 32 MiB 限制")
	}
	return b.Buffer.Write(p)
}
