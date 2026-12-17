package backup

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// Check the QCOW header before passing a path to qemu-img. Imported system
// disks may not reference external data or backing images. A live project's
// own source overlay may have exactly one local, standalone QCOW2 base.
func header(path string, overlay bool) error {
	f, err := openFile(path, false)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [80]byte
	if _, err = io.ReadFull(f, head[:]); err != nil {
		return err
	}
	be := binary.BigEndian
	version := be.Uint32(head[4:8])
	if string(head[:4]) != "QFI\xfb" || (version != 2 && version != 3) || be.Uint32(head[32:36]) != 0 {
		return errors.New("expected an unencrypted QCOW2 image")
	}
	if version == 3 && be.Uint64(head[72:80])&4 != 0 {
		return errors.New("QCOW2 external data not allowed")
	}
	offset, length := be.Uint64(head[8:16]), be.Uint32(head[16:20])
	if offset == 0 && length == 0 {
		return nil
	}
	if !overlay || length == 0 || length > 1023 || offset < 72 || offset > 2<<20 {
		return errors.New("unexpected QCOW2 backing reference")
	}
	name := make([]byte, length)
	if _, err = f.ReadAt(name, int64(offset)); err != nil {
		return err
	}
	base := string(name)
	if !filepath.IsAbs(base) || filepath.Clean(base) != base || strings.IndexFunc(base, unicode.IsControl) >= 0 {
		return errors.New("unsafe QCOW2 backing path")
	}
	if err = checkDir(filepath.Dir(base), false); err != nil {
		return err
	}
	return header(base, false)
}

func qemu(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "qemu-img", args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			return nil, fmt.Errorf("qemu-img %s: %w: %s", args[0], err, strings.TrimSpace(string(failure.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func standalone(ctx context.Context, path string) error {
	if err := header(path, false); err != nil {
		return err
	}
	out, err := qemu(ctx, "info", "--output=json", "-f", "qcow2", path)
	if err != nil {
		return err
	}
	var info struct {
		Format      string            `json:"format"`
		Size        int64             `json:"virtual-size"`
		Backing     string            `json:"backing-filename"`
		FullBacking string            `json:"full-backing-filename"`
		Snapshots   []json.RawMessage `json:"snapshots"`
		Specific    struct {
			Data struct {
				File    string `json:"data-file"`
				Corrupt bool   `json:"corrupt"`
			} `json:"data"`
		} `json:"format-specific"`
	}
	if err = json.Unmarshal(out, &info); err != nil {
		return err
	}
	if info.Size <= 0 || info.Format != "qcow2" || info.Backing != "" || info.FullBacking != "" || len(info.Snapshots) > 0 || info.Specific.Data.File != "" || info.Specific.Data.Corrupt {
		return errors.New("expected standalone QCOW2 without snapshots")
	}
	return nil
}

func flatten(ctx context.Context, src, dst string) error {
	if err := header(src, true); err != nil {
		return err
	}
	if _, err := qemu(ctx, "convert", "-f", "qcow2", "-O", "qcow2", src, dst); err != nil {
		return err
	}
	f, err := openFile(dst, false)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return standalone(ctx, dst)
}
