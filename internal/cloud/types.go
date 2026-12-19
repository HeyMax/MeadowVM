package cloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"meadowvm/internal/images"
	"meadowvm/internal/vm"
)

const Version = "0.8.0-preview"

type Host struct {
	WindowsAccelerator  string `json:"windowsAccelerator"`
	SecureBootProblem   string `json:"secureBootProblem"`
	SecureBootPreparing bool   `json:"secureBootPreparing"`
	SecureBootError     string `json:"secureBootError"`
	WindowsProblem      string `json:"windowsProblem"`
	Name                string `json:"name"`
	OS                  string `json:"os"`
	Arch                string `json:"arch"`
	CPUs                int    `json:"cpus"`
	MemoryMiB           int    `json:"memoryMiB"`
	FreeDiskGiB         int    `json:"freeDiskGiB"`
	Accelerator         string `json:"accelerator"`
	Problem             string `json:"problem"`
	Version             string `json:"version"`
}
type Image struct {
	Family       string     `json:"family"`
	Support      string     `json:"support"`
	Source       string     `json:"source"`
	Published    string     `json:"published"`
	Deprecated   bool       `json:"deprecated"`
	MinMemoryMiB int        `json:"minMemoryMiB"`
	References   int        `json:"references"`
	Cached       bool       `json:"cached"`
	CachedBytes  int64      `json:"cachedBytes"`
	VerifiedAt   *time.Time `json:"verifiedAt,omitempty"`
	MinDiskGiB   int        `json:"minDiskGiB"`
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Arch         string     `json:"arch"`
	Size         int64      `json:"size"`
	Downloaded   int64      `json:"downloaded"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	User         string     `json:"user"`
}
type Request struct {
	// Consumed only on creation. Existing Instance.Network always wins on disk.
	InitialNetwork string `json:"network,omitempty"`
	UseNetKVM      bool   `json:"useNetKVM,omitempty"`
	Workstation    bool   `json:"workstation"`
	Desktop        bool   `json:"desktop"`
	Name           string `json:"name"`
	ImageID        string `json:"imageId"`
	CPUs           int    `json:"cpus"`
	MemoryMiB      int    `json:"memoryMiB"`
	DiskGiB        int    `json:"diskGiB"`
}
type Snapshot struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}
type Instance struct {
	DropAttached       bool  `json:"dropAttached,omitempty"`
	DropCount          int   `json:"dropCount,omitempty"`
	DropBytes          int64 `json:"dropBytes,omitempty"`
	dropBusy           bool
	SetupStopAvailable bool   `json:"setupStopAvailable,omitempty"`
	ShutdownPending    bool   `json:"shutdownPending,omitempty"`
	WindowsNIC         string `json:"windowsNIC,omitempty"`
	DriverImageID      string `json:"driverImageId,omitempty"`
	SecureBoot         bool   `json:"secureBoot"`
	Setup              string `json:"setup,omitempty"`
	SetupMessage       string `json:"setupMessage,omitempty"`
	PayloadBytes       int64  `json:"payloadBytes"`
	ISO                bool   `json:"iso"`
	Windows            bool   `json:"windows"`
	MediaAttached      bool   `json:"mediaAttached"`
	epoch              uint64
	disks              []vm.Volume
	Network            string    `json:"network"`
	Ports              []vm.Port `json:"ports"`
	Standalone         bool      `json:"standalone,omitempty"`
	Request
	ID         string     `json:"id"`
	SSHPort    int        `json:"sshPort"`
	SSHCommand string     `json:"sshCommand,omitempty"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	CreatedAt  time.Time  `json:"createdAt"`
	Ready      bool       `json:"ready"`
	UsedBytes  int64      `json:"usedBytes"`
	Snapshots  []Snapshot `json:"snapshots"`
}
type State struct {
	Remote    bool       `json:"remote,omitempty"`
	Media     []Media    `json:"media"`
	Backups   []Backup   `json:"backups"`
	Volumes   []Volume   `json:"volumes"`
	Host      Host       `json:"host"`
	Images    []Image    `json:"images"`
	Instances []Instance `json:"instances"`
	CSRF      string     `json:"csrf,omitempty"`
}
type Manager struct {
	driverFetch sync.Mutex
	media       map[string]Media
	upload      chan struct{}
	backups     map[string]*Backup
	mu          sync.Mutex
	dir         string
	lock        *os.File
	host        Host
	items       map[string]*Instance
	volumes     map[string]Volume
	catalog     map[string]images.Image
	images      map[string]*Image
	flights     map[string]*flight
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}
type flight struct {
	done chan struct{}
	err  error
}

var validName = regexp.MustCompile("^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$")
var validID = regexp.MustCompile("^v-[a-f0-9]{12}$")
var snapName = regexp.MustCompile("^[\\pL\\pN._ -]{1,40}$")
var ErrMissing = errors.New("未找到指定资源")

func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func Atomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("数据目录 %s 必须是当前用户独占的目录（权限 700）", path)
	}
	return nil
}
func memory() int {
	if runtime.GOOS == "darwin" {
		b, _ := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
		n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		return int(n >> 20)
	}
	b, _ := os.ReadFile("/proc/meminfo")
	var kib int64
	fmt.Sscanf(string(b), "MemTotal: %d", &kib)
	if lim, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if n, _ := strconv.ParseInt(strings.TrimSpace(string(lim)), 10, 64); n > 0 && n/1024 < kib {
			kib = n / 1024
		}
	}
	return int(kib / 1024)
}
func free(dir string) int {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int(uint64(st.Bavail) * uint64(st.Bsize) >> 30)
}
func Inspect(dir string) Host {
	name, _ := os.Hostname()
	if label := strings.TrimSpace(os.Getenv("MEADOWVM_HOST_LABEL")); label != "" && len(label) <= 80 {
		name = label
	}
	h := Host{Name: name, Version: Version, CPUs: runtime.NumCPU(), OS: runtime.GOOS, Arch: runtime.GOARCH, FreeDiskGiB: free(dir), MemoryMiB: memory()}
	if e := vm.CheckWindows(); e != nil {
		h.WindowsProblem = e.Error()
	}
	accel, err := vm.Check()
	h.Accelerator = accel
	h.WindowsAccelerator = accel
	if e := vm.CheckSecureBoot(); e != nil {
		h.SecureBootProblem = e.Error()
	}
	if err != nil {
		h.Problem = err.Error()
	} else if _, err = exec.LookPath("ssh"); err != nil {
		h.Problem = "缺少 ssh，请安装 OpenSSH 客户端"
	} else if _, err = exec.LookPath("ssh-keygen"); err != nil {
		h.Problem = "缺少 ssh-keygen，请安装 OpenSSH 客户端"
	}
	if os.Geteuid() == 0 {
		h.Problem = "请用普通用户运行，避免以 root 启动虚拟机"
	}
	return h
}
func (m *Manager) vmDir(id string) string { return filepath.Join(m.dir, "vms", id) }
func (m *Manager) imageDir() string       { return filepath.Join(m.dir, "images") }
func (m *Manager) spec(v Instance) vm.Spec {
	dir := m.vmDir(v.ID)
	spec := vm.Spec{SecureBoot: v.SecureBoot, Desktop: v.Desktop, Windows: v.Windows, Network: v.Network, Ports: v.Ports, Volumes: v.disks, ID: v.ID, Dir: dir, Base: images.Path(m.imageDir(), m.catalog[v.ImageID]), Seed: filepath.Join(dir, "seed.iso"), CPUs: v.CPUs, MemoryMiB: v.MemoryMiB, DiskGiB: v.DiskGiB, SSHPort: v.SSHPort}
	if v.Windows {
		spec.WindowsNIC = v.WindowsNIC
		if mediaID.MatchString(v.DriverImageID) {
			spec.DriverISO = m.mediaPath(v.DriverImageID)
		}
	}
	if v.ISO {
		spec.Seed = ""
		spec.Base = ""
		if v.MediaAttached {
			spec.ISO = m.mediaPath(v.ImageID)
		}
	}
	if v.PayloadBytes > 0 {
		spec.Payload = m.buildPath(v.ID)
	}
	return spec
}
func (m *Manager) save(v *Instance) error {
	copy := *v
	copy.Ready = false
	copy.SSHCommand = ""
	copy.UsedBytes = 0
	b, err := json.MarshalIndent(copy, "", "  ")
	if err != nil {
		return err
	}
	return Atomic(filepath.Join(m.vmDir(v.ID), "instance.json"), b)
}
func (m *Manager) audit(action, id, result string) {
	f, err := os.OpenFile(filepath.Join(m.dir, "events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(map[string]any{"time": time.Now().UTC(), "action": action, "id": id, "result": result})
}
func minimumSize(id string) int {
	for _, img := range images.Catalog() {
		if img.ID == id && img.MinDiskGiB >= 2 {
			return img.MinDiskGiB
		}
	}
	return 2
}
func (m *Manager) validate(req Request) error {
	if req.Workstation && (req.ImageID != "alpine-3.25.1" || !req.Desktop || req.MemoryMiB < 1024 || req.DiskGiB < 6) {
		return errors.New("轻桌面需要 Alpine 3.25.1 图形实例，至少 1024 MiB 内存和 6 GiB 磁盘")
	}
	if !validName.MatchString(req.Name) {
		return errors.New("名称需以小写字母开头，仅含小写字母、数字和短横线，末尾不能是短横线，最长 40 位")
	}
	if _, ok := m.catalog[req.ImageID]; !ok && !mediaID.MatchString(req.ImageID) {
		return errors.New("镜像不在本机架构的可信目录内")
	}
	if im, ok := m.catalog[req.ImageID]; ok && req.MemoryMiB < im.MinMemoryMiB {
		return fmt.Errorf("该镜像至少需要 %d MiB 内存", im.MinMemoryMiB)
	}
	if req.DiskGiB < minimumSize(req.ImageID) {
		return fmt.Errorf("该镜像最小系统盘为 %d GiB", minimumSize(req.ImageID))
	}
	if req.CPUs < 1 || req.CPUs > 8 || req.MemoryMiB < 512 || req.MemoryMiB > 16384 || req.DiskGiB < 2 || req.DiskGiB > 256 {
		return errors.New("规格超出限制，应为 1–8 核、512–16384 MiB 内存、2–256 GiB 磁盘")
	}
	return nil
}
func transient(s string) bool {
	return s == "uploading" || s == "backing-up" || s == "restoring" || s == "creating" || s == "starting" || s == "stopping" || s == "snapshotting" || s == "deleting"
}
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
