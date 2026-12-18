package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// Volumes are independent QCOW2 files. IDs are also virtio serials, stable
// across changes to block device enumeration in the guest.
type Volume struct{ ID, Path string }

var serialPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,19}$")

func checkPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Ext(path) != ".qcow2" || strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("数据盘必须使用绝对的 .qcow2 路径")
	}
	dir := filepath.Dir(path)
	if _, err := os.Lstat(dir); err != nil {
		return err
	}
	return privateDir(dir)
}

func inspectVolume(ctx context.Context, path string) (info, error) {
	if err := checkPath(path); err != nil {
		return info{}, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return info{}, err
	}
	stat := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return info{}, errors.New("数据盘必须由当前用户独占，不能使用链接")
	}
	disk, err := inspect(ctx, path, false)
	if err != nil {
		return info{}, err
	}
	if !disk.standalone() || disk.Size <= 0 {
		return info{}, errors.New("数据盘必须是独立 qcow2 文件")
	}
	return disk, nil
}

// NewVolume publishes a prepared file via an atomic, non-overwriting link.
func NewVolume(ctx context.Context, path string, sizeGiB int) error {
	if sizeGiB < 1 || sizeGiB > 65536 {
		return errors.New("无效的数据盘容量")
	}
	if err := checkPath(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return os.ErrExist
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".new-*.qcow2")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Close(); err != nil {
		return err
	}
	if _, err = image(ctx, "create", "-q", "-f", "qcow2", tmp.Name(), strconv.Itoa(sizeGiB)+"G"); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0600); err != nil {
		return err
	}
	disk, err := inspectVolume(ctx, tmp.Name())
	if err != nil {
		return err
	}
	if disk.Size != int64(sizeGiB)<<30 {
		return errors.New("数据盘容量校验失败")
	}
	return os.Link(tmp.Name(), path)
}

// GrowVolume intentionally never passes --shrink or -U, so QEMU's own image
// locking and resize checks still apply if another process races us.
func GrowVolume(ctx context.Context, path string, sizeGiB int) error {
	if sizeGiB < 1 || sizeGiB > 65536 {
		return errors.New("无效的数据盘容量")
	}
	disk, err := inspectVolume(ctx, path)
	if err != nil {
		return err
	}
	want := int64(sizeGiB) << 30
	if disk.Size >= want {
		return errors.New("新容量必须大于当前数据盘容量")
	}
	if _, err = image(ctx, "resize", "-q", "-f", "qcow2", path, strconv.Itoa(sizeGiB)+"G"); err != nil {
		return err
	}
	disk, err = inspectVolume(ctx, path)
	if err != nil {
		return err
	}
	if disk.Size != want {
		return errors.New("数据盘扩容后容量校验失败")
	}
	return nil
}

func checkVolumes(ctx context.Context, s Spec) error {
	if len(s.Volumes) > 4 {
		return errors.New("每台云主机最多挂载 4 块数据盘")
	}
	ids := map[string]bool{}
	paths := map[string]bool{DiskPath(s): true, s.Seed: true, s.Base: true, s.ISO: true, s.Payload: true, s.DriverISO: true}
	for _, v := range s.Volumes {
		if !serialPattern.MatchString(v.ID) || ids[v.ID] || paths[v.Path] {
			return fmt.Errorf("数据盘 ID 或路径无效或重复: %q", v.ID)
		}
		ids[v.ID] = true
		paths[v.Path] = true
		if _, err := inspectVolume(ctx, v.Path); err != nil {
			return fmt.Errorf("数据盘 %s: %w", v.ID, err)
		}
	}
	return nil
}
