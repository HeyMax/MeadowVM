package vm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in temporary test machine only. Every interaction requires operator
// review. Only a fixed read-only registry query is allowed, no disk actions.
func inspectGuestSecure(t *testing.T, ctx context.Context, s Spec, out string) {
	t.Helper()
	key := func(k string) {
		if err := SendInput(ctx, s, Input{Key: k}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	wait := func(name string) {
		t.Log("Review snapshot before creating marker", name)
		for {
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if _, err := os.Lstat(filepath.Join(out, name)); err == nil {
				return
			}
			time.Sleep(time.Second)
		}
	}
	capture := func(name string) {
		time.Sleep(3 * time.Second)
		b, err := Screenshot(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(out, name+".png"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key("shift+f10")
	capture("diagnostic")
	wait("type-query")
	for _, r := range "reg query hklm\\system\\currentcontrolset\\control\\secureboot\\state /v uefisecurebootenabled" {
		switch r {
		case ' ':
			key("space")
		case '\\':
			key("backslash")
		case '/':
			key("slash")
		default:
			key(string(r))
		}
	}
	capture("check-command")
	wait("read-value")
	key("ret")
	capture("registry")
}
