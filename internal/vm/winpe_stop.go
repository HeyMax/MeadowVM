package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	goimage "image"
	"image/png"
	"os"
	"time"
)

var ErrNotSetup = errors.New("无法确认处于 Windows 安装初始页面。请打开桌面检查，未强制关机")
var ErrSetupInput = errors.New("未能核对 Windows 安装程序的命令窗口，已停止输入。请打开桌面检查")

func setupDiskIdle(ctx context.Context, s Spec) error {
	if !s.Windows || !s.Desktop || s.ISO == "" {
		return ErrNotSetup
	}
	st, err := os.Lstat(DiskPath(s))
	if err != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return ErrNotSetup
	}
	c, err := connect(ctx, s)
	if err != nil {
		return err
	}
	defer c.Close()
	var rows []struct {
		Device string
		Stats  struct {
			Written *uint64 `json:"wr_bytes"`
			Read    uint64  `json:"rd_bytes"`
		}
	}
	if err = c.execute("query-blockstats", &rows); err != nil {
		return err
	}
	var blank, booted bool
	for _, r := range rows {
		if r.Device == "root" {
			blank = r.Stats.Written != nil && *r.Stats.Written <= 512
		}
		if r.Device == "installer" {
			booted = r.Stats.Read > 64<<20
		}
	}
	if !blank || !booted {
		return ErrNotSetup
	}
	return nil
}

// Exact RGB fingerprints of static UI text in the supported, unscaled
// 800x600 Simplified Chinese installer. Different layouts fail closed.
// Never use a fuzzy OCR match to authorize Enter. No user frame is retained.
func region(img goimage.Image, x, y, w, h int) string {
	sum := sha256.New()
	for row := y; row < y+h; row++ {
		for col := x; col < x+w; col++ {
			r, g, b, _ := img.At(col, row).RGBA()
			sum.Write([]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8)})
		}
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

type peStage uint8

const (
	unknownPE peStage = iota
	installerPE
	promptPE
	commandPE
)

func identifyPE(raw []byte) peStage {
	info, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || info.Width != 800 || info.Height != 600 {
		return unknownPE
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return unknownPE
	}
	if region(img, 55, 29, 163, 18) == "c76481af4ebfd9921828aba6df511d774b0fae102a894b4efe3fd553227b467f" {
		switch region(img, 89, 80, 391, 60) {
		case "168d9e44f861538a624ea1dd42cb5f3dc9ea7dd81f80a1c87a9e85224b4fe1f2", // Language
			"9ec49e3d373a4faed97340f2215fda5177c9924caa76fa622006b0bc1ec04777", // Keyboard
			"5503a208b21b4b9d1374b2c3a6f56d59ef71ca7b3381081f5e7d17e28693f4d4": // Edition selection
			return installerPE
		}
	}
	// Active X:\Windows\System32\cmd.exe title and complete command row
	// through its right margin. Accept both cursor phases at the empty prompt.
	if region(img, 10, 61, 215, 19) != "005920a452ca938fc581975c70cd310ece94c8c61a51cf6e58322060f13de06e" {
		return unknownPE
	}
	switch region(img, 8, 132, 766, 14) {
	case "71dd956acd632be4c274d0a6d133c66e38f5f86c50c78f15d330d3e8f4121897", "db6b48f8f78331b01ddfa6596e2314317a9ccec66c7825928ead309419dbb75c":
		return promptPE
	case "8093c56635393c170dd3eceec935fa1479f2305bb05b873dec5280eabb6af2ab":
		return commandPE
	}
	return unknownPE
}

func peFrame(ctx context.Context, s Spec) (peStage, error) {
	b, e := Screenshot(ctx, s)
	if e != nil {
		return unknownPE, e
	}
	return identifyPE(b), nil
}

// StopSetup is a separate, explicitly confirmed action. It is never selected
// by Stop, a restart, a background job, or an agent. A Windows ISO may still
// be attached to an installed system, so attachment alone is insufficient.
func StopSetup(ctx context.Context, s Spec) error {
	if err := setupDiskIdle(ctx, s); err != nil {
		return err
	}
	key := func(k string) error { return SendInput(ctx, s, Input{Key: k}) }
	frame := func() (peStage, error) { return peFrame(ctx, s) }
	if err := shutdownFromSetup(ctx, frame, key, func() error { return setupDiskIdle(ctx, s) }); err != nil {
		return err
	}
	return waitForExit(ctx, s, 45*time.Second, false)
}

func shutdownFromSetup(ctx context.Context, frame func() (peStage, error), key func(string) error, check func() error) error {
	pause := func(t time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(t):
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	first, err := frame()
	if err != nil {
		return err
	}
	if first != installerPE {
		return ErrNotSetup
	}
	if err = key("shift+f10"); err != nil {
		return err
	}
	// Wait for the new window to finish painting before any text is sent.
	ready := false
	for i := 0; i < 24; i++ {
		if err = pause(200 * time.Millisecond); err != nil {
			return err
		}
		phase, e := frame()
		if e != nil {
			return e
		}
		if phase == promptPE {
			ready = true
			break
		}
	}
	if !ready {
		return ErrSetupInput
	}
	for _, ch := range "wpeutil shutdown" {
		k := string(ch)
		if ch == ' ' {
			k = "spc"
		}
		if err = key(k); err != nil {
			return err
		}
		if err = pause(130 * time.Millisecond); err != nil {
			return err
		}
	}
	if err = check(); err != nil {
		return err
	}
	// Require the exact, unmodified input including all whitespace, and no
	// extra characters. Do not send Return to a different or partial prompt.
	for i := 0; i < 6; i++ {
		if err = pause(120 * time.Millisecond); err != nil {
			return err
		}
		phase, e := frame()
		if e != nil {
			return e
		}
		if phase == commandPE {
			return key("ret")
		}
	}
	return ErrSetupInput
}
