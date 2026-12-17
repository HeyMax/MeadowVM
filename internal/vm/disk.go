package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type info struct {
	Specific struct {
		Data struct {
			DataFile string `json:"data-file"`
		} `json:"data"`
	} `json:"format-specific"`

	Size      int64                   `json:"virtual-size"`
	Backing   string                  `json:"backing-filename"`
	Snapshots []struct{ Name string } `json:"snapshots"`
}

func (d info) standalone() bool { return d.Backing == "" && d.Specific.Data.DataFile == "" }

func image(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "qemu-img", args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			return nil, fmt.Errorf("qemu-img %s: %s", args[0], strings.TrimSpace(string(failure.Stderr)))
		}
		return nil, err
	}
	return data, nil
}

func inspect(ctx context.Context, path string, shared bool) (info, error) {
	var result info
	if err := regular(path); err != nil {
		return result, err
	}
	args := []string{"info", "-f", "qcow2", "--output=json"}
	if shared {
		args = append(args, "-U")
	}
	data, err := image(ctx, append(args, path)...)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(data, &result)
	return result, err
}

func CreateDisk(ctx context.Context, s Spec) error {
	if s.DiskGiB < 1 || s.DiskGiB > 65536 || !filepath.IsAbs(s.Base) {
		return errors.New("无效的系统盘容量或镜像路径")
	}
	f, err := lease(s)
	if err != nil {
		return err
	}
	defer f.Close()
	dst := DiskPath(s)
	if _, err = os.Lstat(dst); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return os.ErrExist
	}
	base, err := inspect(ctx, s.Base, false)
	if err != nil {
		return err
	}
	if !base.standalone() {
		return errors.New("基础镜像不能依赖其他文件")
	}
	if base.Size < 1 || base.Size > int64(s.DiskGiB)<<30 {
		return errors.New("系统盘不能小于镜像的虚拟容量")
	}
	tmp, err := os.CreateTemp(s.Dir, ".new-*.qcow2")
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	_, err = image(ctx, "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", s.Base, tmp.Name(), strconv.Itoa(s.DiskGiB)+"G")
	if err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0600); err != nil {
		return err
	}
	return os.Link(tmp.Name(), dst)
}

var validSnapshot = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")

func Snapshot(ctx context.Context, s Spec, action, id string) error {
	flag := map[string]string{"create": "-c", "restore": "-a", "delete": "-d"}[action]
	if flag == "" || !validSnapshot.MatchString(id) {
		return errors.New("无效的快照操作或 ID")
	}
	f, err := lease(s)
	if err != nil {
		return err
	}
	defer f.Close()
	names, err := Snapshots(ctx, s)
	if err != nil {
		return err
	}
	found := false
	for _, name := range names {
		if name == id {
			found = true
			break
		}
	}
	if found && action == "create" {
		return os.ErrExist
	}
	if !found && action != "create" {
		return os.ErrNotExist
	}
	_, err = image(ctx, "snapshot", "-f", "qcow2", flag, id, DiskPath(s))
	return err
}

func Snapshots(ctx context.Context, s Spec) ([]string, error) {
	if err := validate(s); err != nil {
		return nil, err
	}
	disk, err := inspect(ctx, DiskPath(s), true)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(disk.Snapshots))
	for _, entry := range disk.Snapshots {
		names = append(names, entry.Name)
	}
	return names, nil
}
