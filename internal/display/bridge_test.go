package display

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dial(t *testing.T, srv *httptest.Server, query, origin string, expected int) *websocket.Conn {
	t.Helper()
	h := http.Header{}
	if origin != "" {
		h.Set("Origin", origin)
	}
	dialer := websocket.Dialer{Subprotocols: []string{"binary"}, HandshakeTimeout: 3 * time.Second}
	c, resp, err := dialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/desktop/single-use"+query, h)
	if expected == 101 {
		if err != nil {
			t.Fatalf("upgrade: %v", err)
		}
		if c.Subprotocol() != "binary" {
			t.Fatal("binary WebSocket subprotocol not negotiated")
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	} else {
		if err == nil || resp == nil || resp.StatusCode != expected {
			t.Fatalf("want %d, got %v/%v", expected, resp, err)
		}
		resp.Body.Close()
	}
	return c
}

func TestHandshakeAndClose(t *testing.T) {
	for _, tc := range []struct {
		name, query, origin string
		code                int
	}{
		{"cross-origin", "", "https://untrusted.invalid", 403},
		{"missing-origin", "", "", 403},
		{"query", "?token=invalid", "http://invalid", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, guest := net.Pipe()
			defer guest.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ServeConn(w, r, host) }))
			defer srv.Close()
			dial(t, srv, tc.query, tc.origin, tc.code)
			guest.SetReadDeadline(time.Now().Add(time.Second))
			if n, err := guest.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatal("upstream was not closed on rejection", n, err)
			}
		})
	}
}

func TestFullDuplex(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ServeConn(w, r, host) }))
	defer srv.Close()
	c := dial(t, srv, "", srv.URL, 101)
	guest.SetDeadline(time.Now().Add(4 * time.Second))
	frame := bytes.Repeat([]byte{0, 1, 0xf0, 0x99, 0x20, 0x00, 0xff}, 30000)
	send := make(chan error, 1)
	go func() { _, e := guest.Write(frame); send <- e }()
	input := []byte{5, 1, 0, 8, 0, 12}
	if err := c.WriteMessage(websocket.BinaryMessage, input); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(input))
	if _, err := io.ReadFull(guest, got); err != nil || !bytes.Equal(got, input) {
		t.Fatal("input", got, err)
	}
	var screen []byte
	for len(screen) < len(frame) {
		kind, p, err := c.ReadMessage()
		if kind != websocket.BinaryMessage || err != nil {
			t.Fatalf("frame error: %d %v", kind, err)
		}
		screen = append(screen, p...)
	}
	if err := <-send; err != nil || !bytes.Equal(screen, frame) {
		t.Fatal("frame corrupted", err)
	}
	guest.Close()
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatal(err)
	}
}

func TestRejectText(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ServeConn(w, r, host) }))
	defer srv.Close()
	c := dial(t, srv, "", srv.URL, 101)
	if err := c.WriteMessage(websocket.TextMessage, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseUnsupportedData) {
		t.Fatal(err)
	}
}

func TestSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local QEMU uses a Unix socket")
	}
	root, err := os.MkdirTemp("", "mv-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	path := filepath.Join(root, "v")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Serve(w, r, path) }))
	defer srv.Close()
	dial(t, srv, "", srv.URL, 502)
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	dial(t, srv, "", srv.URL, 502)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c := dial(t, srv, "", srv.URL, 101)
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = server.Write([]byte("RFB 003.008\n")); err != nil {
		t.Fatal(err)
	}
	kind, p, err := c.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || string(p) != "RFB 003.008\n" {
		t.Fatal(kind, err)
	}
	c.Close()
	if n, err := server.Read(make([]byte, 2)); n != 0 || err != io.EOF {
		t.Fatal("browser close did not reach upstream", err)
	}
}

func TestCancelledRequestReleasesIdleConnection(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		ServeConn(w, r.WithContext(ctx), host)
	}))
	defer srv.Close()
	c := dial(t, srv, "", srv.URL, 101)
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stuck idle bridge")
	}
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("stale WebSocket")
	}
	guest.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := guest.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("upstream was not closed: %v", err)
	}
}

func TestOversizedInputRejected(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ServeConn(w, r, host) }))
	defer srv.Close()
	c := dial(t, srv, "", srv.URL, 101)
	go io.Copy(io.Discard, guest)
	_ = c.WriteMessage(websocket.BinaryMessage, make([]byte, (1<<20)+1))
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		t.Fatalf("oversized client payload should close 1009, got %v", err)
	}
}

func TestFailedUpgradeReleasesConnection(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7777/desktop", nil)
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Connection", "upgrade")
	r.Header.Set("Origin", "http://127.0.0.1:7777")
	w := httptest.NewRecorder()
	ServeConn(w, r, host)
	if w.Code != 400 {
		t.Fatalf("got %d", w.Code)
	}
	guest.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := guest.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal(err)
	}
}
