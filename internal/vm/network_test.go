package vm

import (
	"context"
	"strings"
	"testing"
)

func TestNetworkModes(t *testing.T) {
	for _, mode := range []string{"", "isolated", "nat"} {
		s := Spec{SSHPort: 4444, Network: mode, Ports: []Port{{1024, 1}, {65535, 65535}, {8080, 80}, {8081, 80}}}
		if err := s.checkNetwork(); err != nil {
			t.Fatal(err)
		}
		expected := "user,id=net0,restrict=on"
		if mode == "nat" {
			expected = "user,id=net0,restrict=off"
		}
		expected += ",hostfwd=tcp:127.0.0.1:4444-:22,hostfwd=tcp:127.0.0.1:1024-:1,hostfwd=tcp:127.0.0.1:65535-:65535,hostfwd=tcp:127.0.0.1:8080-:80,hostfwd=tcp:127.0.0.1:8081-:80"
		if got := s.netdev(); got != expected {
			t.Errorf("%q got %q", mode, got)
		}
	}
}

func TestNetworkValidation(t *testing.T) {
	cases := []Spec{
		{SSHPort: 1023}, {SSHPort: 65536},
		{SSHPort: 2222, Network: "NAT"},
		{SSHPort: 2222, Network: "isolated,restrict=off"},
		{SSHPort: 2222, Ports: []Port{{1023, 80}}},
		{SSHPort: 2222, Ports: []Port{{65536, 80}}},
		{SSHPort: 2222, Ports: []Port{{1024, 0}}},
		{SSHPort: 2222, Ports: []Port{{1024, 65536}}},
		{SSHPort: 2222, Ports: []Port{{2222, 123}}},
		{SSHPort: 2222, Ports: []Port{{8080, 80}, {8080, 123}}},
		{SSHPort: 2222, Ports: []Port{{8080, 80}, {8081, 81}, {8082, 82}, {8083, 83}, {8084, 84}}},
	}
	for _, s := range cases {
		err := s.checkNetwork()
		if err == nil {
			t.Fatalf("invalid config accepted %+v", s)
		}
		if got := Start(context.Background(), s); got == nil || got.Error() != err.Error() {
			t.Fatalf("Start did not validate first, got %v want %v", got, err)
		}
		if strings.Contains(s.netdev(), "restrict=off") {
			t.Fatal("untrusted mode disabled isolation")
		}
	}
}
