package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"time"

	"meadowvm/internal/backup"
	"meadowvm/internal/vm"
)

// Explicit allow-list, not a serialized Instance: no source paths, network,
// forwarding, monitoring state, or future instance features cross the wire.
type transferSpec struct {
	Arch      string    `json:"arch"`
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	SSHPort   int       `json:"sshPort"`
	Request   Request   `json:"request"`
}

func (m *Manager) checkTransferSpec(doc transferSpec) error {
	img, ok := m.catalog[doc.Request.ImageID]
	if doc.Arch != runtime.GOARCH || !ok || img.Deprecated || img.Arch != doc.Arch || mediaID.MatchString(doc.Request.ImageID) || img.ID != doc.Request.ImageID {
		return errors.New("仅支持同架构且使用受信任目录镜像的 Linux 云主机")
	}
	if !validID.MatchString(doc.ID) || doc.CreatedAt.IsZero() || doc.SSHPort < 1024 || doc.SSHPort > 65535 || doc.Request.UseNetKVM || doc.Request.InitialNetwork != "" {
		return errors.New("迁移元数据中的身份或设备配置无效")
	}
	return m.validate(doc.Request)
}

func (m *Manager) checkExportLocked(id string) (Instance, error) {
	if !validID.MatchString(id) || m.items[id] == nil {
		return Instance{}, ErrMissing
	}
	v := *m.items[id]
	if v.ID != id || v.Status != "stopped" || v.Error != "" || v.Ready || v.ShutdownPending || v.SetupStopAvailable ||
		(v.Workstation && v.Setup != "ready") || (!v.Workstation && v.Setup != "") {
		return Instance{}, errors.New("仅支持已正常关机且初始化完成的 Linux 云主机")
	}
	if v.Windows || v.ISO || v.SecureBoot || v.MediaAttached || v.PayloadBytes != 0 || v.DriverImageID != "" || v.WindowsNIC != "" || len(v.disks) != 0 || len(m.attached(id)) != 0 || len(v.Snapshots) != 0 {
		return Instance{}, errors.New("迁移仅支持不带数据盘、快照、安装盘或测试包的 Linux 云主机")
	}
	if v.Network != "nat" && v.Network != "isolated" {
		return Instance{}, errors.New("网络配置无效")
	}
	if err := m.checkTransferSpec(specForTransfer(v)); err != nil {
		return Instance{}, err
	}
	s := m.spec(v)
	if v.Standalone {
		s.Base = ""
	}
	if err := backup.CheckTransferSource(s.Dir, s.Base, int64(v.DiskGiB)<<30); err != nil {
		return Instance{}, err
	}
	if live, err := vm.State(s); err != nil || live {
		return Instance{}, errors.New("无法确认云主机已停止或系统盘被占用")
	}
	v.Ports = append([]vm.Port{}, v.Ports...)
	v.Snapshots = []Snapshot{}
	return v, nil
}

func specForTransfer(v Instance) transferSpec {
	return transferSpec{Arch: runtime.GOARCH, ID: v.ID, CreatedAt: v.CreatedAt, SSHPort: v.SSHPort, Request: v.Request}
}

// CheckExport is advisory only. ExportGuest repeats the full admission check
// under the state lock before protecting the source against concurrent edits.
func (m *Manager) CheckExport(id string) (Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkExportLocked(id)
}

// ExportGuest is synchronous. The source is never removed or reconfigured.
func (m *Manager) ExportGuest(ctx context.Context, id string, w io.Writer) error {
	return m.exportGuest(ctx, id, nil, w)
}

// ExportExpectedGuest additionally binds the transfer to a prior CheckExport
// result. A start/stop cycle, reconfiguration, or changed identity requires a
// new confirmation even if the selected ID still exists.
func (m *Manager) ExportExpectedGuest(ctx context.Context, expected Instance, w io.Writer) error {
	return m.exportGuest(ctx, expected.ID, &expected, w)
}

func (m *Manager) exportGuest(ctx context.Context, id string, expected *Instance, w io.Writer) (err error) {
	if w == nil {
		return errors.New("缺少迁移输出流")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	v, err := m.checkExportLocked(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if err = m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if expected != nil && (expected.epoch != v.epoch || expected.Request != v.Request || !expected.CreatedAt.Equal(v.CreatedAt) || expected.SSHPort != v.SSHPort || expected.Network != v.Network || expected.Standalone != v.Standalone || expected.Setup != v.Setup || !slices.Equal(expected.Ports, v.Ports)) {
		m.mu.Unlock()
		return errors.New("源云主机已变化，请重新预览")
	}
	source := m.items[id]
	source.Status = "backing-up" // same admission barrier as a local cold export
	m.wg.Add(1)
	m.audit("transfer-export", id, "started")
	m.mu.Unlock()
	defer m.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.ctx, cancel)
	defer func() {
		stop()
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		source.Status = v.Status
		result := "ok"
		if err != nil {
			result = "failed"
		}
		m.audit("transfer-export", id, result)
	}()
	data, err := json.Marshal(specForTransfer(v))
	if err != nil {
		return err
	}
	s := m.spec(v)
	if v.Standalone {
		s.Base = ""
	} else if err = m.checkCache(ctx, m.catalog[v.ImageID], func(int64, int64) {}); err != nil {
		return err
	}
	return backup.ExportTransfer(ctx, s.Dir, s.Base, m.backupDir(""), int64(v.DiskGiB)<<30, data, w)
}

func (m *Manager) acceptTransferLocked(doc transferSpec) error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if err := m.checkTransferSpec(doc); err != nil {
		return err
	}
	for _, other := range m.items {
		if other.ID == doc.ID || other.Name == doc.Request.Name {
			return errors.New("目标上已有相同 ID 或名称的云主机，拒绝覆盖")
		}
	}
	if _, err := os.Lstat(m.vmDir(doc.ID)); !os.IsNotExist(err) {
		return errors.New("目标实例目录已存在或不可安全访问")
	}
	return nil
}

// ImportGuest never registers a provisional instance. Disk IO and checking
// happen outside the state lock. Final collision checks, local port allocation,
// exclusive rename and manager registration happen together under that lock.
func (m *Manager) ImportGuest(ctx context.Context, src io.Reader) (Instance, error) {
	return m.importGuest(ctx, src, m.port, "", "")
}

// ImportExpectedGuest checks that the inner transfer matches the enclosing
// delivery request before any system disk or SSH credential is written.
func (m *Manager) ImportExpectedGuest(ctx context.Context, src io.Reader, id, imageSHA256 string) (Instance, error) {
	if !validID.MatchString(id) || len(imageSHA256) != 64 {
		return Instance{}, errors.New("无效的迁移请求")
	}
	return m.importGuest(ctx, src, m.port, id, imageSHA256)
}

func (m *Manager) importGuest(ctx context.Context, src io.Reader, allocate func() (int, error), expectedID, expectedSHA256 string) (Instance, error) {
	if src == nil {
		return Instance{}, errors.New("缺少迁移输入流")
	}
	if err := ctx.Err(); err != nil {
		return Instance{}, err
	}
	m.mu.Lock()
	if err := m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return Instance{}, err
	}
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	var doc transferSpec
	stage, err := backup.ReceiveTransfer(ctx, m.vmDir(""), src, func(data []byte) (int64, error) {
		if json.Unmarshal(data, &doc) != nil {
			return 0, errors.New("无效的迁移元数据")
		}
		// Strict, versioned encoding rejects duplicate fields and extra instructions.
		canonical, e := json.Marshal(doc)
		if e != nil || !bytes.Equal(data, canonical) {
			return 0, errors.New("不支持的迁移元数据格式")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if e = m.acceptTransferLocked(doc); e != nil {
			return 0, e
		}
		if expectedID != "" && (doc.ID != expectedID || m.catalog[doc.Request.ImageID].SHA256 != expectedSHA256) {
			return 0, errors.New("迁移内容与已确认的主机或镜像不符")
		}
		return int64(doc.Request.DiskGiB) << 30, nil
	})
	if err != nil {
		return Instance{}, err
	}
	defer stage.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = m.acceptTransferLocked(doc); err != nil {
		return Instance{}, err
	}
	if err = ctx.Err(); err != nil {
		return Instance{}, err
	}
	var port int
	for i := 0; i < 24; i++ {
		port, err = allocate()
		if err != nil {
			return Instance{}, err
		}
		if port != doc.SSHPort && port >= 1024 && port <= 65535 && !m.inUse(port, "") {
			break
		}
		port = 0
	}
	if port == 0 {
		return Instance{}, errors.New("无法为迁移主机分配新的 SSH 端口")
	}
	v := Instance{Request: doc.Request, ID: doc.ID, CreatedAt: doc.CreatedAt, Standalone: true, Status: "stopped", SSHPort: port, Network: "isolated", Snapshots: []Snapshot{}, Ports: []vm.Port{}}
	if v.Workstation {
		v.Setup = "ready"
		v.SetupMessage = "桌面环境已准备好"
	}
	meta, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return Instance{}, err
	}
	published, err := stage.Publish(ctx, m.vmDir(v.ID), meta, doc.SSHPort, port)
	if published {
		saved := v
		m.items[v.ID] = &saved
		result := "ok"
		if err != nil {
			result = "sync-failed"
		}
		m.audit("transfer-import", v.ID, result)
		return v, err
	}
	return Instance{}, err
}
