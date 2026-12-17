// Package images prepares verified, read-only cloud images and NoCloud seeds.
package images

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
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
	ID, Name, Arch, URL, SHA256, User  string
	Size                               int64
	MinDiskGiB, MinMemoryMiB           int
	Family, Support, Source, Published string
	Deprecated                         bool
}

// Only release-reviewed pins are compiled into the binary. The maintenance
// checker reads this same file and never changes it at runtime.
//
//go:embed catalog.json
var catalogJSON []byte

var pins = func() []Image {
	var list []Image
	if err := json.Unmarshal(catalogJSON, &list); err != nil {
		panic("invalid embedded image catalog: " + err.Error())
	}
	return list
}()

func Catalog() []Image { return catalog(runtime.GOARCH) }

func catalog(arch string) []Image {
	var result []Image
	for _, image := range pins {
		if image.Arch == arch {
			result = append(result, image)
		}
	}
	return result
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
