package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"meadowvm/internal/images"
	"meadowvm/internal/vm"
)

func Prepare(dir string) error { return privateDir(dir) }
func Open(dir string) (*Manager, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("数据目录必须为绝对路径")
	}
	for _, sub := range []string{"", "vms", "images", "volumes", "backups", "media"} {
		if err := privateDir(filepath.Join(dir, sub)); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(filepath.Join(dir, "meadowvm.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("此目录正在被另一个 MeadowVM 进程使用: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{dir: dir, host: Inspect(dir), lock: lock, items: map[string]*Instance{}, catalog: map[string]images.Image{}, images: map[string]*Image{}, flights: map[string]*flight{}, ctx: ctx, cancel: cancel}
	for _, img := range images.Catalog() {
		m.catalog[img.ID] = img
		m.images[img.ID] = &Image{Family: img.Family, Support: img.Support, Source: img.Source, Published: img.Published, MinMemoryMiB: img.MinMemoryMiB, Deprecated: img.Deprecated, MinDiskGiB: minimumSize(img.ID), ID: img.ID, Name: img.Name, Arch: img.Arch, User: img.User, Size: img.Size, Status: "missing"}
	}
	m.upload = make(chan struct{}, 1)
	if err := m.loadMedia(); err != nil {
		m.Close()
		return nil, err
	}
	if err := m.load(); err != nil {
		m.Close()
		return nil, err
	}
	if err := m.loadBackups(); err != nil {
		m.Close()
		return nil, err
	}
	if err := m.loadVolumes(); err != nil {
		m.Close()
		return nil, err
	}
	for _, img := range m.catalog {
		if _, e := os.Lstat(images.Path(m.imageDir(), img)); e == nil {
			_ = m.Download(img.ID)
		}
	}
	m.wg.Add(1)
	go m.watch()
	return m, nil
}
func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
	m.lock.Close()
}
func (m *Manager) load() error {
	dirs, err := os.ReadDir(filepath.Join(m.dir, "vms"))
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !validID.MatchString(d.Name()) {
			continue
		}
		if !d.IsDir() {
			return fmt.Errorf("拒绝非目录实例 %s", d.Name())
		}
		if e := privateDir(m.vmDir(d.Name())); e != nil {
			return e
		}
		b, e := os.ReadFile(filepath.Join(m.vmDir(d.Name()), "instance.json"))
		if e != nil {
			return e
		}
		var v Instance
		if e = json.Unmarshal(b, &v); e != nil || v.ID != d.Name() || m.validate(v.Request) != nil || v.ISO != mediaID.MatchString(v.ImageID) || (v.ISO && !v.Desktop) || (!v.ISO && (v.Windows || v.MediaAttached)) || v.SSHPort < 1024 || v.SSHPort > 65535 {
			return fmt.Errorf("实例 %s 元数据无效，已停止加载以保留磁盘", d.Name())
		}
		if err := validateDeviceIDs(v); err != nil {
			return fmt.Errorf("实例 %s 设备配置无效: %w", v.ID, err)
		}
		if v.Network == "" {
			v.Network = "isolated"
		}
		if v.Ports == nil {
			v.Ports = []vm.Port{}
		}
		spec := m.spec(v)
		live, e := vm.State(spec)
		switch {
		case e != nil:
			v.Status = "error"
			v.Error = e.Error()
		case live:
			v.Status = "running"
			if strings.HasPrefix(v.Error, "等待客户机关闭超时，") {
				v.Error = vm.ErrPowerPending.Error()
				v.ShutdownPending = true
			}
			if !v.ShutdownPending {
				v.Error = ""
			}
		default:
			if _, err := os.Stat(vm.DiskPath(spec)); err != nil {
				v.Status = "error"
				v.Error = "创建未完成，可以重试启动或删除实例"
			} else {
				v.Status = "stopped"
				v.ShutdownPending = false
				v.Error = ""
				ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
				snaps, err := vm.Snapshots(ctx, spec)
				cancel()
				if err != nil {
					v.Error = err.Error()
				} else {
					v.Snapshots = merge(v.Snapshots, snaps)
				}
			}
		}
		if e == nil {
			m.recoverDrop(&v, live)
		}
		if v.Setup == "installing" {
			v.Setup = "error"
			v.SetupMessage = "上次安装已中断，请重试"
		}
		m.items[v.ID] = &v
	}
	return nil
}
func merge(known []Snapshot, ids []string) []Snapshot {
	out := []Snapshot{}
	for _, id := range ids {
		snap := Snapshot{ID: id, Name: id}
		for _, s := range known {
			if s.ID == id {
				snap = s
				break
			}
		}
		out = append(out, snap)
	}
	return out
}
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := State{Media: m.mediaList(), Backups: m.backupList(), Volumes: m.volumeList(), Host: m.host, Instances: []Instance{}, Images: []Image{}}
	state.Host.FreeDiskGiB = free(m.dir)
	for _, im := range images.Catalog() {
		x := *m.images[im.ID]
		x.References = m.references(im.ID)
		if f, err := os.Lstat(images.Path(m.imageDir(), im)); err == nil && f.Mode().IsRegular() {
			x.Cached = true
			x.CachedBytes = f.Size()
		}
		state.Images = append(state.Images, x)
	}
	for _, v := range m.items {
		x := *v
		x.Snapshots = append([]Snapshot{}, v.Snapshots...)
		x.disks = m.attached(x.ID)
		if st, err := os.Stat(vm.DiskPath(m.spec(x))); err == nil {
			x.UsedBytes = int64(st.Sys().(*syscall.Stat_t).Blocks) * 512
			x.SetupStopAvailable = x.Status == "running" && st.Size() <= 2<<20 && m.setupMedia(x)
		}
		if !x.ISO {
			x.SSHCommand = "ssh " + strings.Join(m.sshArgs(x, true), " ")
		}
		state.Instances = append(state.Instances, x)
	}
	sort.Slice(state.Instances, func(i, j int) bool { return state.Instances[i].CreatedAt.After(state.Instances[j].CreatedAt) })
	return state
}
func (m *Manager) sshArgs(v Instance, display bool) []string {
	return SSHArgs(m.dir, v, m.catalog[v.ImageID].User, display)
}
func SSHArgs(root string, v Instance, user string, display bool) []string {
	dir := filepath.Join(root, "vms", v.ID)
	key := filepath.Join(dir, "id_ed25519")
	known := "UserKnownHostsFile=" + strconv.Quote(strings.ReplaceAll(filepath.Join(dir, "known_hosts"), "%", "%%"))
	if display {
		key = quote(key)
		known = quote(known)
	}
	return []string{"-F", "/dev/null", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "StrictHostKeyChecking=accept-new", "-o", known, "-i", key, "-p", strconv.Itoa(v.SSHPort), user + "@127.0.0.1"}
}
func (m *Manager) probe(v Instance) bool {
	ctx, cancel := context.WithTimeout(m.ctx, 4*time.Second)
	defer cancel()
	args := append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=2"}, m.sshArgs(v, false)...)
	args = append(args, "true")
	return exec.CommandContext(ctx, "ssh", args...).Run() == nil
}
func (m *Manager) watch() {
	defer m.wg.Done()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	round := 0
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
			round++
			m.mu.Lock()
			var candidates []Instance
			for _, v := range m.items {
				if v.Status == "running" && !v.dropBusy {
					candidates = append(candidates, *v)
				}
			}
			m.mu.Unlock()
			done := make(chan struct{}, len(candidates))
			for _, v := range candidates {
				go func(v Instance) {
					defer func() { done <- struct{}{} }()
					live, err := vm.State(m.spec(v))
					ready := v.Ready
					if live && (!ready || round%15 == 0) {
						if v.ISO {
							ready = true
						} else {
							ready = m.probe(v)
						}
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					current := m.items[v.ID]
					if current == nil || current.Status != "running" || current.epoch != v.epoch || current.dropBusy {
						return
					}
					if err != nil {
						current.Ready = false
						current.Error = err.Error()
						return
					}
					current.Ready = live && ready
					if current.Ready && current.Setup == "waiting" {
						m.setupLocked(current)
					}
					if !live {
						current.Status = "stopped"
						current.ShutdownPending = false
						current.Error = ""
						if current.DropAttached {
							if e := m.forgetDrop(current); e != nil {
								current.Error = e.Error()
							}
						}
						_ = m.save(current)
						m.audit("guest-stop", v.ID, "ok")
					}
				}(v)
			}
			for range candidates {
				<-done
			}
		}
	}
}
func (m *Manager) downloadLocked(id string) *flight {
	if f := m.flights[id]; f != nil {
		return f
	}
	f := &flight{done: make(chan struct{})}
	m.flights[id] = f
	im := m.images[id]
	p := m.catalog[id]
	_, statErr := os.Lstat(images.Path(m.imageDir(), p))
	verify := !os.IsNotExist(statErr)
	if verify {
		im.Status = "verifying"
	} else {
		im.Status = "downloading"
	}
	im.VerifiedAt = nil
	im.Error = ""
	im.Downloaded = 0
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 40*time.Minute)
		defer cancel()
		progress := func(n, total int64) {
			m.mu.Lock()
			defer m.mu.Unlock()
			im.Downloaded = n
			if total > 0 {
				im.Size = total
			}
		}
		var err error
		if verify {
			err = m.checkCache(ctx, p, progress)
		} else {
			_, err = images.Ensure(ctx, m.imageDir(), p, progress)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil {
			im.Status = "error"
			im.Error = err.Error()
		} else {
			im.Status = "ready"
			now := time.Now().UTC()
			im.VerifiedAt = &now
			im.Downloaded = im.Size
		}
		m.audit("image", id, im.Status)
		f.err = err
		close(f.done)
		delete(m.flights, id)
	}()
	return f
}
func (m *Manager) Download(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.images[id] == nil {
		return ErrMissing
	}
	if m.images[id].Status != "ready" {
		m.downloadLocked(id)
	}
	return nil
}
func (m *Manager) ensure(id string) error {
	m.mu.Lock()
	if m.images[id].Status == "ready" {
		p := m.catalog[id]
		if st, err := os.Lstat(images.Path(m.imageDir(), p)); err == nil && st.Mode().IsRegular() && st.Size() == p.Size && m.images[id].VerifiedAt != nil && !st.ModTime().After(*m.images[id].VerifiedAt) {
			m.mu.Unlock()
			return nil
		}
	}
	f := m.downloadLocked(id)
	m.mu.Unlock()
	<-f.done
	return f.err
}
func (m *Manager) Log(id string) (string, error) {
	m.mu.Lock()
	v := m.items[id]
	if v == nil {
		m.mu.Unlock()
		return "", ErrMissing
	}
	path := vm.LogPath(m.spec(*v))
	m.mu.Unlock()
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const limit = 64 << 10
	if info.Size() > limit {
		if _, err = f.Seek(-limit, io.SeekEnd); err != nil {
			return "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	return strings.ToValidUTF8(string(b), "�"), err
}
func (m *Manager) port() (int, error) {
	for i := 0; i < 24; i++ {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if !m.inUse(p, "") {
			return p, nil
		}
	}
	return 0, errors.New("没有可用的本机端口")
}
