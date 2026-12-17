package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"meadowvm/internal/backup"
	"meadowvm/internal/vm"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Backup struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	InstanceID   string    `json:"instanceId"`
	InstanceName string    `json:"instanceName"`
	CreatedAt    time.Time `json:"createdAt"`
	UsedBytes    int64     `json:"usedBytes"`
	Status       string    `json:"status"`
	Error        string    `json:"error"`
}
type archive struct {
	Instance
	Label string    `json:"backupName"`
	At    time.Time `json:"backupTime"`
	Arch  string    `json:"backupArch"`
}

var backupID = regexp.MustCompile("^b-[0-9a-f]{12}$")

func (m *Manager) backupDir(id string) string { return filepath.Join(m.dir, "backups", id) }
func (m *Manager) backupList() []Backup {
	out := []Backup{}
	for _, b := range m.backups {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (m *Manager) readBackup(id string) (*Backup, archive, []byte, error) {
	var doc archive
	data, size, err := backup.Read(m.backupDir(id))
	if err != nil {
		return nil, doc, nil, err
	}
	if json.Unmarshal(data, &doc) != nil || !validID.MatchString(doc.ID) || !snapName.MatchString(doc.Label) || doc.Arch != runtime.GOARCH || m.validate(doc.Request) != nil || mediaID.MatchString(doc.ImageID) || doc.ISO || doc.Windows || !doc.Standalone || doc.Network != "isolated" || len(doc.Ports) != 0 {
		return nil, doc, nil, errors.New("备份架构或元数据不兼容")
	}
	return &Backup{ID: id, Name: doc.Label, InstanceID: doc.ID, InstanceName: doc.Name, UsedBytes: size, CreatedAt: doc.At, Status: "ready"}, doc, data, nil
}
func (m *Manager) loadBackups() error {
	m.backups = map[string]*Backup{}
	entries, err := os.ReadDir(m.backupDir(""))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !backupID.MatchString(id) {
			continue
		}
		b, _, _, err := m.readBackup(id)
		if err != nil {
			b = &Backup{ID: id, Name: id, Status: "error", Error: err.Error()}
		}
		m.backups[id] = b
	}
	return nil
}
func (m *Manager) Backup(id, label string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	label = strings.TrimSpace(label)
	if !snapName.MatchString(label) {
		return errors.New("备份名称无效")
	}
	v := m.items[id]
	if v == nil {
		return ErrMissing
	}
	if v.PayloadBytes > 0 {
		return errors.New("备份前请先移除游戏测试包")
	}
	if v.ISO {
		return errors.New("ISO 实例目前不支持整盘备份")
	}
	if v.Status != "stopped" {
		return errors.New("备份前请先正常关机")
	}
	for _, b := range m.backups {
		if b.Name == label {
			return errors.New("备份名已存在")
		}
	}
	if live, err := vm.State(m.spec(*v)); err != nil || live {
		return errors.New("无法确认主机已停机")
	}
	b := &Backup{ID: "b-" + Token(6), Name: label, InstanceID: id, InstanceName: v.Name, CreatedAt: time.Now().UTC(), Status: "creating"}
	if free(m.dir) < 2 {
		return errors.New("备份空间不足")
	}
	snap := archive{Instance: Instance{ID: id, Setup: v.Setup, Request: v.Request, CreatedAt: v.CreatedAt, Network: "isolated", Standalone: true, Status: "stopped", SSHPort: v.SSHPort, Snapshots: []Snapshot{}, Ports: []vm.Port{}}, At: b.CreatedAt, Label: label, Arch: runtime.GOARCH}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	m.backups[b.ID] = b
	v.Status = "backing-up"
	v.Error = ""
	m.audit("backup-create", b.ID, "started")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Hour)
		defer cancel()
		err := backup.Export(ctx, m.vmDir(id), m.backupDir(b.ID), data)
		var size int64
		if err == nil {
			_, size, err = backup.Read(m.backupDir(b.ID))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		v.Status = "stopped"
		if err != nil {
			b.Status = "error"
			b.Error = err.Error()
			v.Error = "备份失败：" + err.Error()
			m.audit("backup-create", b.ID, "failed")
			return
		}
		b.Status = "ready"
		b.UsedBytes = size
		m.audit("backup-create", b.ID, "ok")
	}()
	return nil
}
func (m *Manager) ManageBackup(id, op string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.backups[id]
	if b == nil {
		return ErrMissing
	}
	if b.Status == "creating" || b.Status == "restoring" {
		return errors.New("备份正在使用中")
	}
	if op == "delete" {
		target := filepath.Join(m.dir, ".deleted-"+id+"-"+Token(4))
		if e := os.Rename(m.backupDir(id), target); e != nil && !os.IsNotExist(e) {
			return e
		}
		delete(m.backups, id)
		if e := os.RemoveAll(target); e != nil {
			return e
		}
		m.audit("backup-delete", id, "ok")
		return nil
	}
	if op != "restore" {
		return ErrMissing
	}
	_, doc, data, err := m.readBackup(id)
	if err != nil {
		return err
	}
	for _, v := range m.items {
		if v.ID == doc.ID || v.Name == doc.Name {
			return errors.New("原云主机或同名主机仍存在，禁止覆盖")
		}
	}
	if int64(free(m.dir)) < (b.UsedBytes>>30)+1 {
		return errors.New("恢复空间不足")
	}
	port, err := m.port()
	if err != nil {
		return err
	}
	v := doc.Instance
	v.Status = "restoring"
	v.SSHPort = port
	v.Ready = false
	m.items[v.ID] = &v
	b.Status = "restoring"
	b.Error = ""
	m.audit("backup-restore", id, "started")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Hour)
		defer cancel()
		err := backup.Restore(ctx, m.backupDir(id), m.vmDir(doc.ID), data)
		m.mu.Lock()
		defer m.mu.Unlock()
		b.Status = "ready"
		if err != nil {
			delete(m.items, doc.ID)
			b.Error = fmt.Sprintf("恢复失败：%v", err)
			m.audit("backup-restore", id, "failed")
			return
		}
		v.Status = "stopped"
		v.Error = ""
		if err = m.save(&v); err != nil {
			v.Status = "error"
			v.Error = err.Error()
			m.audit("backup-restore", id, "failed")
			return
		}
		m.audit("backup-restore", id, "ok")
	}()
	return nil
}
