package vm

import "testing"

func TestLimitedEvents(t *testing.T) {
	good, bad := 0.35, 1.2
	for _, test := range []Input{{Key: "ctrl+alt+delete"}, {Key: "enter"}, {Key: "win+r"}, {X: &good, Y: &good}} {
		if _, err := test.command(); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []Input{{Key: "quit"}, {Key: "ctrl++"}, {Key: "ctrl+ctrl+x"}, {X: &bad, Y: &good}, {X: &good}, {Key: "esc", Y: &bad}, {X: &good, Y: &good, Button: "wheel"}} {
		if _, err := test.command(); err == nil {
			t.Fatal(test)
		}
	}
}
