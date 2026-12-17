// Package images prepares verified, read-only cloud images and NoCloud seeds.
package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

type Image struct {
	ID, Name, Arch, URL, SHA256, User string
	Size                              int64
}

// SHA-256 digests of the official QCOW2 files, independently checked against
// Alpine's .sha512 and Debian's SHA512SUMS. Update the ID with the image.
func Catalog() []Image { return catalog(runtime.GOARCH) }
func catalog(arch string) []Image {
	const prefix = "https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/alpine-3.25.1-"
	img := Image{ID: "alpine-3.25.1", Name: "Alpine Linux 3.25.1", Arch: arch, User: "alpine"}
	switch arch {
	case "arm64":
		img.URL = prefix + "aarch64-cloudinit-r0.qcow2"
		img.SHA256 = "14f19b593d903232e40f874d28fe63b4f32b726f1ac9ac92887b97c94b00e612"
		img.Size = 217579520
	case "amd64":
		img.URL = prefix + "x86_64-cloudinit-r0.qcow2"
		img.SHA256 = "d4b629ff291d20b96d4d8a2bd136bdd355faee3e48fe4352926f68c2a8503c58"
		img.Size = 172359680
	default:
		return nil
	}
	return []Image{img, debian(arch)}
}

func debian(arch string) Image {
	const release = "20260712-2537"
	img := Image{ID: "debian-13-" + release, Name: "Debian 13", Arch: arch, User: "debian",
		URL: "https://cloud.debian.org/images/cloud/trixie/" + release + "/debian-13-genericcloud-" + arch + "-" + release + ".qcow2"}
	switch arch {
	case "arm64":
		img.SHA256 = "a3aa455be91fb458a20fad5db4f4c814f7e86d985cea360a28ad64054c3f0bab"
		img.Size = 335413248
	case "amd64":
		img.SHA256 = "2cab162ddebb1ef083cca8f8261f77c93ae70f98252aabfeb1d8a28c30b191b1"
		img.Size = 340393984
	}
	return img
}

func Path(dir string, img Image) string {
	return filepath.Join(dir, img.ID+"-"+img.Arch+".qcow2")
}

var client = &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 5 || req.URL.Scheme != "https" {
		return errors.New("unexpected cloud image redirect")
	}
	return nil
}}

// Ensure verifies existing files on every call. An incomplete or corrupt
// download never replaces an existing base disk. Progress runs synchronously.
func Ensure(ctx context.Context, dir string, img Image, progress func(int64, int64)) (string, error) {
	if img.ID == "" || img.Arch == "" || filepath.Base(img.ID) != img.ID || filepath.Base(img.Arch) != img.Arch || img.Size <= 0 || len(img.SHA256) != 64 {
		return "", errors.New("invalid image metadata")
	}
	if _, err := hex.DecodeString(img.SHA256); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := Path(dir, img)
	if st, e := os.Lstat(path); e == nil {
		if !st.Mode().IsRegular() {
			return "", errors.New("image cache entry is not a regular file")
		}
		if st.Size() == img.Size {
			src, e := os.Open(path)
			if e != nil {
				return "", e
			}
			e = copyChecked(ctx, io.Discard, src, img, nil)
			src.Close()
			if e == nil {
				if progress != nil {
					progress(img.Size, img.Size)
				}
				return path, nil
			}
			if !errors.Is(e, errDigest) {
				return "", e
			}
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, img.URL, nil)
	if err != nil {
		return "", err
	}
	if req.URL.Scheme != "https" {
		return "", errors.New("cloud image URL must use HTTPS")
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("image download: %s", resp.Status)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != img.Size {
		return "", fmt.Errorf("wrong image length %d, expected %d", resp.ContentLength, img.Size)
	}
	dst, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(dst.Name())
	defer dst.Close()
	if err = copyChecked(ctx, dst, resp.Body, img, progress); err != nil {
		return "", err
	}
	if err = dst.Chmod(0444); err != nil {
		return "", err
	}
	if err = dst.Sync(); err != nil {
		return "", err
	}
	if err = dst.Close(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = os.Rename(dst.Name(), path); err != nil {
		return "", err
	}
	if progress != nil {
		progress(img.Size, img.Size)
	}
	return path, nil
}

var errDigest = errors.New("image size or SHA-256 mismatch")

func copyChecked(ctx context.Context, dst io.Writer, src io.Reader, img Image, progress func(int64, int64)) error {
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	var n int64
	var last time.Time
	buf := make([]byte, 256<<10)
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		size, e := src.Read(buf)
		if size > 0 {
			n += int64(size)
			if n > img.Size {
				return errDigest
			}
			if _, err := out.Write(buf[:size]); err != nil {
				return err
			}
			if progress != nil && n < img.Size && time.Since(last) > 150*time.Millisecond {
				progress(n, img.Size)
				last = time.Now()
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if n != img.Size || hex.EncodeToString(h.Sum(nil)) != img.SHA256 {
		return errDigest
	}
	return nil
}
