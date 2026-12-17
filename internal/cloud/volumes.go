package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"meadowvm/internal/vm"
)

type Volume struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SizeGiB    int       `json:"sizeGiB"`
	UsedBytes  int64     `json:"usedBytes"`
	InstanceID string    `json:"instanceId"`
	CreatedAt  time.Time `json:"createdAt"`
}

var volumeID = regexp.MustCompile("^d-[a-f0-9]{12}$")

func (m *Manager) volDir(id string) string  { return filepath.Join(m.dir, "volumes", id) }
func (m *Manager) volPath(id string) string { return filepath.Join(m.volDir(id), "data.qcow2") }
func (m *Manager) attached(id string) []vm.Volume {
	var out []vm.Volume
	for _, vol := range m.volumes {
		if vol.InstanceID == id {
			out = append(out, vm.Volume{ID: vol.ID, Path: m.volPath(vol.ID)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (m *Manager) loadVolumes() error {
	m.volumes = make(map[string]Volume)
	dirs, err := os.ReadDir(m.volDir(""))
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !volumeID.MatchString(dir.Name()) {
			continue
		}
		if err := privateDir(m.volDir(dir.Name())); err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(m.volDir(dir.Name()), "meta.json"))
		if err != nil {
			return err
		}
		var v Volume
		if json.Unmarshal(b, &v) != nil || v.ID != dir.Name() || (v.InstanceID != "" && m.items[v.InstanceID] == nil) {
			return fmt.Errorf("云盘 %s 元数据异常", dir.Name())
		}
		m.volumes[v.ID] = v
	}
	return nil
}
func (m *Manager) saveVolume(v Volume) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if e = Atomic(filepath.Join(m.volDir(v.ID), "meta.json"), b); e != nil {
		return e
	}
	m.volumes[v.ID] = v
	return nil
}
func (m *Manager) Volume(action, id, name, instance string, size int) (Volume, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, found := m.volumes[id]
	ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
	defer cancel()
	if !found && action != "create" {
		return Volume{}, ErrMissing
	}
	if (action == "create" || action == "resize") && (size < 1 || size > 512) {
		return Volume{}, errors.New("容量范围为 1–512 GiB")
	}
	if v.InstanceID != "" && action != "detach" {
		return Volume{}, errors.New("请先卸载云盘")
	}
	switch action {
	case "create":
		name = strings.TrimSpace(name)
		if !snapName.MatchString(name) {
			return Volume{}, errors.New("云盘名称无效")
		}
		for _, vv := range m.volumes {
			if vv.Name == name {
				return Volume{}, errors.New("云盘名称已存在")
			}
		}
		v = Volume{ID: "d-" + Token(6), Name: name, CreatedAt: time.Now().UTC(), SizeGiB: size}
		if err := os.Mkdir(m.volDir(v.ID), 0700); err != nil {
			return Volume{}, err
		}
		if err := vm.NewVolume(ctx, m.volPath(v.ID), size); err != nil {
			_ = os.RemoveAll(m.volDir(v.ID))
			return Volume{}, err
		}
	case "attach", "detach":
		if action == "detach" {
			instance = v.InstanceID
		}
		guest := m.items[instance]
		if guest == nil {
			return Volume{}, ErrMissing
		}
		if guest.Windows && action == "attach" {
			return Volume{}, errors.New("此 Windows 配置暂不支持额外挂载数据盘")
		}
		if guest.Status != "stopped" && !(action == "detach" && guest.Status == "error") {
			return Volume{}, errors.New("请先关闭云主机")
		}
		live, err := vm.State(m.spec(*guest))
		if err != nil {
			return Volume{}, err
		}
		if live {
			return Volume{}, errors.New("云主机仍在运行")
		}
		if action == "attach" {
			if len(m.attached(instance)) >= 4 {
				return Volume{}, errors.New("每台最多挂载 4 块数据盘")
			}
			v.InstanceID = instance
		} else {
			v.InstanceID = ""
		}
	case "resize":
		if size <= v.SizeGiB {
			return Volume{}, errors.New("扩容必须大于现有容量")
		}
		if err := vm.GrowVolume(ctx, m.volPath(v.ID), size); err != nil {
			return Volume{}, err
		}
		v.SizeGiB = size
	case "delete":
		stage := filepath.Join(m.dir, ".deleted-"+v.ID+"-"+Token(4))
		if err := os.Rename(m.volDir(v.ID), stage); err != nil {
			return Volume{}, err
		}
		delete(m.volumes, id)
		if err := os.RemoveAll(stage); err != nil {
			return Volume{}, err
		}
	default:
		return Volume{}, ErrMissing
	}
	if action != "delete" {
		if err := m.saveVolume(v); err != nil {
			return Volume{}, err
		}
	}
	m.audit("volume-"+action, v.ID, "ok")
	return v, nil
}
func (m *Manager) volumeList() []Volume {
	out := []Volume{}
	for _, v := range m.volumes {
		if st, err := os.Stat(m.volPath(v.ID)); err == nil {
			v.UsedBytes = st.Sys().(*syscall.Stat_t).Blocks * 512
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (m *Manager) Events() ([]json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []json.RawMessage{}
	f, e := os.OpenFile(filepath.Join(m.dir, "events.jsonl"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if os.IsNotExist(e) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	const limit = 256 << 10
	if st.Size() > limit {
		if _, e = f.Seek(-limit, io.SeekEnd); e != nil {
			return nil, e
		}
	}
	b, e := io.ReadAll(io.LimitReader(f, limit))
	if e != nil {
		return nil, e
	}
	lines := bytes.Split(b, []byte{'\n'})
	for i := len(lines) - 1; i >= 0 && len(out) < 200; i-- {
		if json.Valid(lines[i]) {
			out = append(out, lines[i])
		}
	}
	return out, nil
}
