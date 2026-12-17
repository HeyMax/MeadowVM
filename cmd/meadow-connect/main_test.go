package main

import (
	"context"
	"encoding/json"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHost(t *testing.T) {
	for _, host := range []string{"mac.local", "mynode", "192.0.2.12", "2001:db8::1"} {
		if !validHost(host) {
			t.Fatal(host)
		}
	}
	for _, host := range []string{"", "-v", "me@host", "a:b", "127.0.0.1:5900", "http://host", "x\ny", "a/host", "000.50.060.1", ".."} {
		if validHost(host) {
			t.Fatal(host)
		}
	}
}
func TestBridge(t *testing.T) {
	conns := make(chan net.Conn, 1)
	a := &app{key: random(), dial: func(ctx context.Context, d request) (net.Conn, error) {
		local, remote := net.Pipe()
		conns <- remote
		return local, nil
	}}
	srv := httptest.NewUnstartedServer(a)
	a.host = srv.Listener.Addr().String()
	srv.Start()
	defer srv.Close()
	defer a.end(nil)
	post := func(path, origin, key string, status int) string {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(`{"host":"allowed.local","user":"owner"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Origin", origin)
		res, e := srv.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		var out struct{ Ticket string }
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out.Ticket
	}
	post("/connect", "https://example.org", a.key, 403)
	post("/connect", srv.URL, "", 401)
	ticket := post("/connect", srv.URL, a.key, 200)
	if len(ticket) != 64 {
		t.Fatal("missing ticket")
	}
	peer := <-conns
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(5 * time.Second))
	post("/connect", srv.URL, a.key, 409)
	dial := func(ticket string) (*websocket.Conn, error) {
		c, _, err := websocket.DefaultDialer.Dial("ws://"+a.host+"/api/desktop/"+ticket, http.Header{"Origin": {srv.URL}})
		return c, err
	}
	if c, e := dial("fake"); e == nil {
		c.Close()
		t.Fatal("accepted fake ticket")
	}
	c, e := dial(ticket)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	if duplicate, e := dial(ticket); e == nil {
		duplicate.Close()
		t.Fatal("replayed ticket")
	}
	if _, e = io.WriteString(peer, "RFB 003.008\n"); e != nil {
		t.Fatal(e)
	}
	typ, frame, e := c.ReadMessage()
	if e != nil || typ != websocket.BinaryMessage || string(frame) != "RFB 003.008\n" {
		t.Fatalf("forward failed: %v", e)
	}
	if err := c.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(frame))
	if _, err := io.ReadFull(peer, buf); err != nil || string(buf) != string(frame) {
		t.Fatal("reverse failed")
	}
	post("/disconnect", srv.URL, a.key, 200)
	if _, err := peer.Read(buf); err == nil {
		t.Fatal("disconnect not honored")
	}
}
