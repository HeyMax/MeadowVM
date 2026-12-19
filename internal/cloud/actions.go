package cloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"meadowvm/internal/images"
	"meadowvm/internal/vm"
)

// Admission is serialized with state transitions. Reserve capacity before starting any job.
func (m *Manager) admit(r Request, except string) error {
	if m.host.Problem != "" {
		return errors.New(m.host.Problem)
	}
	if m.host.MemoryMiB == 0 {
		return errors.New("无法读取物理内存容量")
	}
	mem, cpus := r.MemoryMiB, r.CPUs
	for _, v := range m.items {
		if v.ID == except || v.Status == "stopped" {
			continue
		}
		mem += v.MemoryMiB
		cpus += v.CPUs
	}
	if mem > m.host.MemoryMiB*3/4 {
		return errors.New("内存配额不足，至少为宿主机保留 25%")
	}
	if cpus > m.host.CPUs*2 {
		return errors.New("运行中云主机的总核数不能超过主机逻辑核数的两倍")
	}
	if free(m.dir) < 2 {
		return errors.New("宿主机可用磁盘不足 2 GiB")
	}
	return nil
}
func CreationNetwork(value string) (string, error) {
	switch value {
	case "", "nat":
		return "nat", nil
	case "isolated":
		return value, nil
	default:
		return "", errors.New("网络模式必须为 nat 或 isolated")
	}
}
func (m *Manager) Create(r Request) (Instance, error) {
	network, e := CreationNetwork(r.InitialNetwork)
	if e != nil {
		return Instance{}, e
	}
	r.InitialNetwork = ""
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Workstation {
		r.Desktop = true
	}
	if err := m.validate(r); err != nil {
		return Instance{}, err
	}
	for _, v := range m.items {
		if v.Name == r.Name {
			return Instance{}, errors.New("此名称已存在")
		}
	}
	if im, ok := m.catalog[r.ImageID]; ok && im.Deprecated {
		return Instance{}, errors.New("该镜像已停止新建，请选择新版")
	}
	if err := m.admit(r, ""); err != nil {
		return Instance{}, err
	}
	media, isISO := m.media[r.ImageID]
	if r.ImageID == NetKVMID {
		return Instance{}, errors.New("驱动光盘不能用于安装系统")
	}
	withNIC := r.UseNetKVM
	if withNIC {
		d, exists := m.media[NetKVMID]
		if !media.Windows || m.host.Arch != "arm64" || !exists || d.Windows || d.SHA256 != images.NetKVMHash {
			return Instance{}, errors.New("请先在镜像库中为 Windows ARM64 准备网卡驱动")
		}
		r.UseNetKVM = false // only a create-time instruction. Persist the actual devices.
	}
	if mediaID.MatchString(r.ImageID) && !isISO {
		return Instance{}, ErrMissing
	}
	if isISO {
		r.Desktop = true
	}
	if media.Windows && (r.MemoryMiB < 4096 || r.DiskGiB < 64 || r.CPUs < 2) {
		return Instance{}, errors.New("Windows 11 至少需要 2 核、4096 MiB 内存、64 GiB 系统盘")
	}
	if media.Windows {
		if m.host.SecureBootProblem != "" || m.host.SecureBootPreparing {
			return Instance{}, errors.New("请先在镜像库完成安全启动固件准备")
		}
		if m.host.WindowsProblem != "" {
			return Instance{}, errors.New(m.host.WindowsProblem)
		}
		if _, e := exec.LookPath("swtpm"); e != nil {
			return Instance{}, errors.New("需先安装 swtpm 软件 TPM，详见安装指南")
		}
	}
	port, err := m.port()
	if err != nil {
		return Instance{}, err
	}
	v := &Instance{SecureBoot: media.Windows, ISO: isISO, MediaAttached: isISO, Windows: media.Windows, Network: network, Ports: []vm.Port{}, ID: "v-" + Token(6), Request: r, CreatedAt: time.Now().UTC(), SSHPort: port, Snapshots: []Snapshot{}, Status: "creating"}
	if withNIC {
		v.WindowsNIC = "virtio"
		v.DriverImageID = NetKVMID
	}
	if r.Workstation {
		v.Setup = "waiting"
		v.SetupMessage = "正在准备 Linux 系统"
	}
	if err := os.Mkdir(m.vmDir(v.ID), 0700); err != nil {
		return Instance{}, err
	}
	if err = m.save(v); err != nil {
		_ = os.RemoveAll(m.vmDir(v.ID))
		return Instance{}, err
	}
	m.items[v.ID] = v
	m.queue(v, "create", Snapshot{})
	return *v, nil
}

// Match the one installer whose text layout has been verified. The disk
// and current setup screen are independently verified at execution time.
func (m *Manager) setupMedia(v Instance) bool {
	const zhCN = "cd573df724862300895d0f5d0836e663756d22cc4e964c752efdc05b4fc09e8b"
	return v.Windows && v.ISO && v.MediaAttached && m.media[v.ImageID].SHA256 == zhCN
}
func (m *Manager) Action(id, op string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.actionLocked(id, op)
	return err
}
func (m *Manager) actionLocked(id, op string) (<-chan error, error) {
	v := m.items[id]
	if v == nil {
		return nil, ErrMissing
	}
	if v.Setup == "installing" && op != "force-stop" {
		return nil, errors.New("正在安装桌面，请稍候")
	}
	if transient(v.Status) || v.dropBusy {
		return nil, errors.New("有操作正在进行，请稍后再试")
	}
	s := m.spec(*v)
	live, err := vm.State(s)
	if err != nil {
		return nil, err
	}
	switch op {
	case "start", "start-online":
		if op == "start-online" && (v.Status != "stopped" || v.Network != "isolated") {
			return nil, errors.New("仅已关机的隔离实例可以联网启动")
		}
		if live {
			return nil, errors.New("云主机已在运行")
		}
		if err = m.admit(v.Request, id); err != nil {
			return nil, err
		}
		if op == "start-online" {
			next := *v
			next.Network = "nat"
			if err = m.save(&next); err != nil {
				return nil, err
			}
			v.Network = "nat"
		}
		v.Status = "starting"
	case "stop", "restart", "force-stop", "stop-setup":
		if op == "stop-setup" && !m.setupMedia(*v) {
			return nil, vm.ErrNotSetup
		}
		if !live {
			return nil, errors.New("云主机未运行")
		}
		v.Status = "stopping"
	case "delete":
		if len(m.attached(id)) > 0 {
			return nil, errors.New("请先卸载所有数据盘")
		}
		if live {
			return nil, errors.New("请先关闭云主机再删除")
		}
		// Move only the verified instance directory out of the inventory atomically.
		staged := filepath.Join(m.dir, ".deleted-"+v.ID+"-"+Token(4))
		if err = os.Rename(s.Dir, staged); err != nil {
			return nil, err
		}
		delete(m.items, id)
		_ = os.Remove(filepath.Join(m.dir, "setup-"+id+".log"))
		err = os.RemoveAll(staged)
		if err != nil {
			m.audit(op, id, "cleanup-failed")
			return nil, err
		}
		m.audit(op, id, "ok")
		return nil, nil
	default:
		return nil, ErrMissing
	}
	return m.queue(v, op, Snapshot{}), nil
}
func (m *Manager) Snapshot(id, op, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if v.Windows {
		return errors.New("Windows 系统盘、固件和 TPM 必须一起保护，当前不支持单盘快照")
	}
	if v.Status != "stopped" {
		return errors.New("冷快照需要先关机")
	}
	var snap Snapshot
	if op == "create" {
		name := strings.TrimSpace(value)
		if !snapName.MatchString(name) {
			return errors.New("快照名称无效")
		}
		for _, x := range v.Snapshots {
			if x.Name == name {
				return errors.New("已有同名快照")
			}
		}
		snap = Snapshot{ID: "s-" + Token(6), Name: name, CreatedAt: time.Now().UTC()}
	} else if op == "delete" || op == "restore" {
		for _, x := range v.Snapshots {
			if x.ID == value {
				snap = x
			}
		}
		if snap.ID == "" {
			return ErrMissing
		}
	} else {
		return ErrMissing
	}
	v.Status = "snapshotting"
	m.queue(v, "snapshot-"+op, snap)
	return nil
}
func (m *Manager) boot(ctx context.Context, v Instance) error {
	if v.ISO {
		return m.bootISO(ctx, v, m.spec(v))
	}
	if !v.Standalone {
		if err := m.ensure(v.ImageID); err != nil {
			return err
		}
	}
	s := m.spec(v)
	live, err := vm.State(s)
	if err != nil {
		return err
	}
	if live {
		return errors.New("云主机已启动")
	}
	priv := filepath.Join(s.Dir, "id_ed25519")
	if _, err = os.Lstat(vm.DiskPath(s)); errors.Is(err, os.ErrNotExist) {
		if v.Standalone {
			return errors.New("还原系统盘缺失，已停止启动")
		}
		if _, err = os.Lstat(priv); errors.Is(err, os.ErrNotExist) {
			if out, e := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-f", priv, "-C", "meadowvm-"+v.ID, "-N", "").CombinedOutput(); e != nil {
				return fmt.Errorf("SSH 密钥创建失败: %w %s", e, out)
			}
		}
		pub, err := os.ReadFile(priv + ".pub")
		if err != nil {
			return err
		}
		if err = images.Seed(s.Seed, v.ID, v.Name, m.catalog[v.ImageID].User, strings.TrimSpace(string(pub))); err != nil {
			return err
		}
		if err = vm.CreateDisk(ctx, s); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if _, err = os.Stat(priv); err != nil {
		return err
	}
	return vm.Start(ctx, s)
}
func (m *Manager) queue(v *Instance, op string, snap Snapshot) <-chan error {
	result := make(chan error, 1)
	v.Ready = false
	v.Error = ""
	v.ShutdownPending = false
	v.epoch++
	item := *v
	item.disks = m.attached(v.ID)
	m.audit(op, item.ID, "started")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 42*time.Minute)
		defer cancel()
		s := m.spec(item)
		var err error
		switch op {
		case "create", "start", "start-online":
			err = m.boot(ctx, item)
		case "stop-setup":
			err = vm.StopSetup(ctx, s)
		case "stop", "force-stop", "restart":
			err = vm.Stop(ctx, s, op == "force-stop")
			if err == nil && op == "restart" {
				err = m.boot(ctx, item)
			}
		default:
			action := strings.TrimPrefix(op, "snapshot-")
			err = vm.Snapshot(ctx, s, action, snap.ID)
		}
		live, stateErr := vm.State(s)
		if err == nil {
			err = stateErr
		}
		if (op == "stop" || op == "stop-setup") && !live && stateErr == nil && errors.Is(err, vm.ErrPowerPending) {
			err = nil
		}
		if err == nil && (op == "create" || op == "start" || op == "start-online" || op == "restart") && !live {
			err = errors.New("虚拟机启动后已退出，请检查日志")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if op == "start-online" && !live && stateErr == nil && err != nil {
			v.Network = "isolated"
		}
		if v.DropAttached && stateErr == nil && (!live || (op == "restart" && err == nil)) {
			if e := m.forgetDrop(v); e != nil && err == nil {
				err = e
			}
		}
		if err == nil && op == "snapshot-create" {
			v.Snapshots = append(v.Snapshots, snap)
		}
		if err == nil && op == "snapshot-delete" {
			for i, x := range v.Snapshots {
				if x.ID == snap.ID {
					v.Snapshots = append(v.Snapshots[:i], v.Snapshots[i+1:]...)
					break
				}
			}
		}
		v.Status = "stopped"
		if live {
			v.Status = "running"
			v.Ready = v.ISO
		} else if stateErr != nil || (err != nil && !strings.HasPrefix(op, "snapshot-")) {
			v.Status = "error"
		}
		outcome := "ok"
		if err != nil {
			v.Error = err.Error()
			v.ShutdownPending = live && (errors.Is(err, vm.ErrPowerPending) || errors.Is(err, vm.ErrNotSetup) || errors.Is(err, vm.ErrSetupInput))
			outcome = "failed"
		}
		if e := m.save(v); e != nil {
			v.Error = "元数据写入失败：" + e.Error()
			err = errors.New(v.Error)
			outcome = "failed"
		}
		m.audit(op, item.ID, outcome)
		result <- err
		close(result)
	}()
	return result
}
