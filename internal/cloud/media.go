package cloud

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
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode"

	"meadowvm/internal/vm"
)

const MaxISO int64 = 12 << 30

var mediaID = regexp.MustCompile("^iso-[0-9a-f]{16}$")

type Media struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arch      string `json:"arch"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Windows   bool   `json:"windows"`
	ArchKnown bool   `json:"archKnown"`
}

func (m *Manager) mediaDir(id string) string  { return filepath.Join(m.dir, "media", id) }
func (m *Manager) mediaPath(id string) string { return filepath.Join(m.mediaDir(id), "install.iso") }
func (m *Manager) loadMedia() error {
	m.media = map[string]Media{}
	entries, e := os.ReadDir(m.mediaDir(""))
	if e != nil {
		return e
	}
	for _, d := range entries {
		if !mediaID.MatchString(d.Name()) {
			continue
		}
		if !d.IsDir() {
			return fmt.Errorf("介质目录无效 %s", d.Name())
		}
		if e = privateDir(m.mediaDir(d.Name())); e != nil {
			return e
		}
		b, err := os.ReadFile(filepath.Join(m.mediaDir(d.Name()), "media.json"))
		if err != nil {
			return err
		}
		var item Media
		if json.Unmarshal(b, &item) != nil || item.ID != d.Name() || item.Arch != runtime.GOARCH || len(item.SHA256) != 64 || item.Size < 32768 || item.Size > MaxISO {
			return fmt.Errorf("介质元数据无效 %s", d.Name())
		}
		m.media[item.ID] = item
	}
	return nil
}
func (m *Manager) mediaList() []Media {
	out := []Media{}
	for _, m := range m.media {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Check standard ISO/UDF descriptors and detect obvious architecture mismatches.
// This cannot establish trust in a local installer. No filesystem is mounted.
func inspectISO(name string, head []byte) (bool, error) {
	valid := false
	for pos := 16 * 2048; pos+6 < len(head) && pos < 64*2048; pos += 2048 {
		switch string(head[pos+1 : pos+6]) {
		case "CD001", "NSR02", "NSR03", "BEA01":
			valid = true
		}
	}
	if !valid {
		return false, errors.New("未找到 ISO 9660 或 UDF 文件系统标记")
	}
	data := bytes.ToUpper(head)
	arm := bytes.Contains(data, []byte("BOOTAA64.EFI")) || bytes.Contains(data, []byte("BOOTAA64EFI"))
	x86 := bytes.Contains(data, []byte("BOOTX64.EFI")) || bytes.Contains(data, []byte("BOOTX64 EFI"))
	known := arm || x86
	if !known {
		name = strings.ToLower(name)
		arm = strings.Contains(name, "arm64") || strings.Contains(name, "aarch64")
		x86 = strings.Contains(name, "x64") || strings.Contains(name, "x86_64") || strings.Contains(name, "amd64")
	}
	if (runtime.GOARCH == "arm64" && x86 && !arm) || (runtime.GOARCH == "amd64" && arm && !x86) {
		return false, fmt.Errorf("镜像与宿主架构不匹配，请使用 %s 安装盘", runtime.GOARCH)
	}
	return known, nil
}
func (m *Manager) Import(ctx context.Context, name string, windows bool, size int64, src io.Reader) (Media, error) {
	name = strings.TrimSpace(name)
	if !strings.HasSuffix(strings.ToLower(name), ".iso") || len(name) > 200 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return Media{}, errors.New("请选择有效的 .iso 文件")
	}
	if size < 65536 || size > MaxISO {
		return Media{}, errors.New("安装镜像必须有已知大小，且不超过 12 GiB")
	}
	if int64(free(m.dir)) < ((size+(1<<30)-1)>>30)+1 {
		return Media{}, errors.New("磁盘空间不足，无法保存安装介质")
	}
	select {
	case m.upload <- struct{}{}:
		defer func() { <-m.upload }()
	default:
		return Media{}, errors.New("另一个镜像正在导入")
	}
	tmp, e := os.MkdirTemp(m.mediaDir(""), ".import-*")
	if e != nil {
		return Media{}, e
	}
	defer os.RemoveAll(tmp)
	f, e := os.OpenFile(filepath.Join(tmp, "install.iso"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return Media{}, e
	}
	defer f.Close()
	head := make([]byte, min(size, 8<<20))
	if _, e = io.ReadFull(src, head); e != nil {
		return Media{}, e
	}
	known, e := inspectISO(name, head)
	if e != nil {
		return Media{}, e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(h, f), io.MultiReader(bytes.NewReader(head), io.LimitReader(src, size-int64(len(head))+1)))
	if e != nil {
		return Media{}, e
	}
	if n != size {
		return Media{}, errors.New("安装盘长度不符")
	}
	if err := ctx.Err(); err != nil {
		return Media{}, err
	}
	if e = f.Chmod(0400); e != nil {
		return Media{}, e
	}
	if e = f.Sync(); e != nil {
		return Media{}, e
	}
	if e = f.Close(); e != nil {
		return Media{}, e
	}
	digest := hex.EncodeToString(h.Sum(nil))
	item := Media{ID: "iso-" + digest[:16], Name: name, Arch: runtime.GOARCH, ArchKnown: known, Size: n, SHA256: digest, Windows: windows}
	b, _ := json.Marshal(item)
	if e = Atomic(filepath.Join(tmp, "media.json"), b); e != nil {
		return Media{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.media[item.ID]; ok {
		return Media{}, errors.New("该安装盘已导入，请在镜像库中查看")
	}
	if e = os.Rename(tmp, m.mediaDir(item.ID)); e != nil {
		return Media{}, e
	}
	m.media[item.ID] = item
	m.audit("iso-import", item.ID, "ok")
	return item, nil
}
func (m *Manager) DeleteMedia(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.media[id]; !ok {
		return ErrMissing
	}
	for _, v := range m.items {
		if v.DriverImageID == id {
			return errors.New("此驱动盘仍有实例使用，请先卸载驱动盘")
		}
		if v.ImageID == id && v.MediaAttached {
			return errors.New("安装盘仍挂载在实例中")
		}
	}
	dst := filepath.Join(m.dir, ".deleted-"+id+"-"+Token(4))
	if err := os.Rename(m.mediaDir(id), dst); err != nil {
		return err
	}
	delete(m.media, id)
	m.audit("iso-delete", id, "ok")
	return os.RemoveAll(dst)
}
func (m *Manager) Eject(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if !v.ISO || !v.MediaAttached || v.Status != "stopped" {
		return errors.New("仅能从已关机的安装盘实例弹出光盘")
	}
	if live, e := vm.State(m.spec(*v)); e != nil || live {
		return errors.New("无法确认虚拟机已关机")
	}
	next := *v
	next.MediaAttached = false
	if e := m.save(&next); e != nil {
		return e
	}
	*v = next
	m.audit("iso-eject", id, "ok")
	return nil
}
func (m *Manager) Console(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return "", ErrMissing
	}
	if !v.Desktop || v.Status != "running" {
		return "", errors.New("请先启动带图形桌面的实例")
	}
	if !vm.Running(m.spec(*v)) {
		return "", errors.New("无法确认桌面进程身份")
	}
	return vm.DisplaySocket(m.spec(*v))
}
func (m *Manager) verifyMedia(id, path string) error {
	m.mu.Lock()
	item, ok := m.media[id]
	m.mu.Unlock()
	if !ok {
		return ErrMissing
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() != item.Size {
		return errors.New("安装介质已改变")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	f.Close()
	if e != nil || hex.EncodeToString(h.Sum(nil)) != item.SHA256 {
		return errors.New("安装介质校验未通过")
	}
	return nil
}
func (m *Manager) bootISO(ctx context.Context, v Instance, s vm.Spec) error {
	if s.ISO != "" {
		if err := m.verifyMedia(v.ImageID, s.ISO); err != nil {
			return err
		}
	}
	if s.DriverISO != "" {
		if err := m.verifyMedia(v.DriverImageID, s.DriverISO); err != nil {
			return fmt.Errorf("驱动光盘不可用，请在关机后重新选择或卸载: %w", err)
		}
	}
	if _, err := os.Lstat(vm.DiskPath(s)); os.IsNotExist(err) {
		if !v.MediaAttached {
			return errors.New("没有可启动的系统盘或安装介质")
		}
		if e := vm.NewSystemDisk(ctx, s); e != nil {
			return e
		}
	} else if err != nil {
		return err
	}
	return vm.Start(ctx, s)
}
