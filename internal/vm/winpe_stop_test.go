package vm

import (
	"bytes"
	"context"
	"errors"
	goimage "image"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSetupStopFailsClosed(t *testing.T) {
	// A login screen, a changed console, extra text or a disk write must
	// never turn into an unverified Return key.
	var empty bytes.Buffer
	if e := png.Encode(&empty, goimage.NewRGBA(goimage.Rect(0, 0, 800, 600))); e != nil {
		t.Fatal(e)
	}
	if identifyPE(empty.Bytes()) != unknownPE || identifyPE([]byte("not a frame")) != unknownPE {
		t.Fatal("unexpected screen match")
	}
	for _, test := range []struct {
		first, second, last peStage
		dirty               bool
		want                error
	}{
		{unknownPE, unknownPE, unknownPE, false, ErrNotSetup},
		{installerPE, promptPE, unknownPE, false, ErrSetupInput},
		{installerPE, promptPE, commandPE, true, ErrNotSetup},
		{installerPE, promptPE, commandPE, false, nil},
	} {
		count := 0
		read := func() (peStage, error) {
			count++
			switch count {
			case 1:
				return test.first, nil
			case 2:
				return test.second, nil
			}
			return test.last, nil
		}
		keys := []string{}
		send := func(k string) error { keys = append(keys, k); return nil }
		guard := func() error {
			if test.dirty {
				return ErrNotSetup
			}
			return nil
		}
		err := shutdownFromSetup(context.Background(), read, send, guard)
		if !errors.Is(err, test.want) {
			t.Fatal(test, err)
		}
		if test.first == unknownPE && len(keys) != 0 {
			t.Fatal("sent keys to unrecognized screen")
		}
		if err != nil && strings.Contains(strings.Join(keys, ","), "ret") {
			t.Fatal("submitted without verification")
		}
		if err == nil && strings.Join(keys, "") != "shift+f10wpeutilspcshutdownret" {
			t.Fatal(keys)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := shutdownFromSetup(ctx, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPowerTimeoutDoesNotForceOrClaimShutdown(t *testing.T) {
	s := testSpec(t)
	f, err := lease(s)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = waitForExit(context.Background(), s, 25*time.Millisecond, false); !errors.Is(err, ErrPowerPending) {
		t.Fatal(err)
	}
	if _, err = State(s); !errors.Is(err, errBusy) {
		t.Fatal("lost live process lock", err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = waitForExit(context.Background(), s, time.Second, false); err != nil {
		t.Fatal(err)
	}
}

func TestSetupCapturedFrames(t *testing.T) {
	dir := os.Getenv("MEADOWVM_TEST_WINPE_FRAMES")
	if dir == "" {
		t.Skip("opt-in, requires unmodified Windows Setup screenshots")
	}
	for name, want := range map[string]peStage{"before": installerPE, "prompt": promptPE, "command": commandPE} {
		data, err := os.ReadFile(dir + "/" + name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		if got := identifyPE(data); got != want {
			t.Fatalf("%s: %d want %d", name, got, want)
		}
	}
}
