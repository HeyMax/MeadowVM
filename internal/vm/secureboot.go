package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Pin package bytes from Debian 13's signed InRelease -> main/binary-arm64/
// Packages.xz -> qemu-efi-aarch64 / ovmf. No package scripts or test keys are used.
var firmwareURL = "https://deb.debian.org/debian/pool/main/e/edk2/qemu-efi-aarch64_2025.02-8+deb13u1_all.deb"
var packageSize = 5122856
var packageDigest = "a00b2411a79c8aeafd95a7c868ac3cd1aab592f1af9fff965f02d81a625276ed"

const secureVars = "uefi-vars-secure.fd"

type firmwareFile struct {
	member, name, digest string
	size                 int64
}

var pinned = []firmwareFile{
	{"./usr/share/AAVMF/AAVMF_CODE.secboot.fd", "AAVMF_CODE.secboot.fd", "655bcbc1e715200d9b4bf417fa5b06d49e2998304712bf9ac121064e278dae56", 64 << 20},
	{"./usr/share/AAVMF/AAVMF_VARS.ms.fd", "AAVMF_VARS.ms.fd", "1d8176e781f24c97cd3c0ddd4c50222bb163066ecc41934b89e8636ad0d5740a", 64 << 20},
	{"./usr/share/doc/qemu-efi-aarch64/copyright", "copyright", "a7540ec9d19d4160e863b0582161572853d5732610b8b16166f4913e9fda7d33", 18202},
	{"./usr/share/doc/qemu-efi-aarch64/README.Debian", "README.Debian", "975edf85de1e73d65b3925d906320b0dc5d8be8ff2ea99ca6cf69e440cdda6c2", 3129},
}

func init() {
	if runtime.GOARCH == "amd64" {
		firmwareURL = "https://deb.debian.org/debian/pool/main/e/edk2/ovmf_2025.02-8+deb13u1_all.deb"
		packageSize = 5779964
		packageDigest = "78e0d54df11fc77406cb7a0bc9a39e5bca6d1cbe06556b91d9a73491c52decdf"
		pinned = []firmwareFile{
			{"./usr/share/OVMF/OVMF_CODE_4M.secboot.fd", "OVMF_CODE_4M.secboot.fd", "1a46295574430cfb7f825ee3e4dc64b052acbef08e310377ed7c64cb757a9dc1", 3653632},
			{"./usr/share/OVMF/OVMF_VARS_4M.ms.fd", "OVMF_VARS_4M.ms.fd", "0d12f9839018a68f4b13c9819cbf607b8b62d566f9c9dd7966550d93335f06b2", 540672},
			{"./usr/share/doc/ovmf/copyright", "copyright", "a7540ec9d19d4160e863b0582161572853d5732610b8b16166f4913e9fda7d33", 18202},
			{"./usr/share/doc/ovmf/README.Debian", "README.Debian", "a56581462a68080d6868ee102379d7c27af694f3382489e6215a8f2ae3350abe", 3763},
		}
	}
}

var preparing sync.Mutex

func secureDir() (string, error) {
	if runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64" {
		return "", errors.New("一键准备安全启动固件目前仅支持 ARM64 与 AMD64")
	}
	base := os.Getenv("MEADOWVM_SECURE_FIRMWARE_DIR")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share", "meadowvm", "firmware", runtime.GOARCH)
	}
	if !filepath.IsAbs(base) || filepath.Clean(base) == "/" {
		return "", errors.New("安全启动固件目录必须是专用绝对路径")
	}
	return filepath.Join(base, "debian-2025.02-8-deb13u1"), nil
}

func verifyFirmware(dir string) error {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return errors.New("请先准备安全启动固件")
	}
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("安全启动固件目录应为用户私有目录")
	}
	for _, blob := range pinned {
		path := filepath.Join(dir, blob.name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != blob.size || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return fmt.Errorf("安全启动固件文件异常: %s", blob.name)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(f, blob.size+1))
		f.Close()
		if err != nil || n != blob.size || hex.EncodeToString(hash.Sum(nil)) != blob.digest {
			return fmt.Errorf("安全启动文件校验失败: %s", blob.name)
		}
	}
	return nil
}

// CheckSecureBoot checks the exact firmware bundle, independently of swtpm.
func CheckSecureBoot() error {
	dir, err := secureDir()
	if err != nil {
		return err
	}
	return verifyFirmware(dir)
}

// PrepareSecureBoot downloads a fixed official package into memory and
// publishes a verified private bundle atomically. Never touches VM state.
func PrepareSecureBoot(ctx context.Context) error {
	if !preparing.TryLock() {
		return errors.New("正在准备安全启动固件")
	}
	defer preparing.Unlock()
	dir, err := secureDir()
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		return verifyFirmware(dir)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, firmwareURL, nil)
	if err != nil {
		return err
	}
	client := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || req.URL.Scheme != "https" || !strings.HasSuffix(req.URL.Hostname(), ".debian.org") {
			return errors.New("固件下载仅允许 Debian 官方 HTTPS 地址")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载 Debian UEFI 固件失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Debian 固件下载失败，HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(packageSize)+1))
	if err != nil {
		return err
	}
	return installBundle(ctx, dir, data)
}

func installBundle(ctx context.Context, dir string, data []byte) error {
	if len(data) != packageSize || fmt.Sprintf("%x", sha256.Sum256(data)) != packageDigest {
		return errors.New("Debian 固件包 SHA-256 校验失败")
	}
	compressed, err := arMember(data, "data.tar.xz")
	if err != nil {
		return err
	}
	parent := filepath.Dir(dir)
	if err = privateDir(parent); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".prepare-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, f := range pinned {
		dst, err := os.OpenFile(filepath.Join(staging, f.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		// Stream one exact regular member to stdout; never unpack archive paths.
		flag := "-xOf"
		if runtime.GOOS == "linux" {
			flag = "-xJOf"
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/tar", flag, "-", f.member)
		cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
		cmd.Stdin = bytes.NewReader(compressed)
		cmd.Stdout = dst
		err = cmd.Run()
		closeErr := dst.Close()
		if err != nil {
			return fmt.Errorf("无法从 Debian 固件包解出 %s，请检查 tar 和 xz 支持: %w", f.name, err)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err = verifyFirmware(staging); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(staging, dir); err != nil {
		return err
	}
	return verifyFirmware(dir)
}

func arMember(data []byte, name string) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		return nil, errors.New("固件包格式错误")
	}
	for data = data[8:]; len(data) >= 60; {
		size, err := strconv.ParseUint(strings.TrimSpace(string(data[48:58])), 10, 32)
		if err != nil || string(data[58:60]) != "\x60\n" || size > uint64(len(data)-60) {
			break
		}
		n := int(size)
		if strings.TrimSuffix(strings.TrimSpace(string(data[:16])), "/") == name {
			return data[60 : 60+n], nil
		}
		next := 60 + n + n%2
		if next > len(data) {
			break
		}
		data = data[next:]
	}
	return nil, errors.New("固件包缺少目标数据")
}

func (h *host) configureSecure(s Spec) error {
	if !s.graphical() {
		return errors.New("安全启动需要图形实例")
	}
	dir, err := secureDir()
	if err != nil {
		return err
	}
	if err = verifyFirmware(dir); err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(s.Dir, "uefi-vars.fd")); !os.IsNotExist(err) {
		return errors.New("实例已含旧版 UEFI 变量，请新建安全启动实例。旧状态未改动")
	}
	if err = copyVars(filepath.Join(dir, pinned[1].name), filepath.Join(s.Dir, secureVars)); err != nil {
		return err
	}
	h.firmware = filepath.Join(dir, pinned[0].name)
	h.persistent = true

	return nil
}
