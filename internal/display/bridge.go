// Package display carries an RFB byte stream between a private VNC endpoint
// and the browser. The caller must authorize the origin and consume a
// single-use ticket before entering this package. No cookie authenticates RFB.
package display

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeTimeout = 15 * time.Second
	pingPeriod   = 25 * time.Second
	readTimeout  = 75 * time.Second
)

// Serve connects only to a Unix socket selected by the VM manager. A guest
// must not be able to choose a host, port or arbitrary filesystem path.
func Serve(w http.ResponseWriter, r *http.Request, socketPath string) {
	if !valid(w, r) {
		return
	}
	dir, dirErr := os.Lstat(filepath.Dir(socketPath))
	socket, err := os.Lstat(socketPath)
	if !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath ||
		dirErr != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 ||
		err != nil || socket.Mode()&os.ModeSocket == 0 {
		http.Error(w, "desktop unavailable", http.StatusBadGateway)
		return
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	conn, err := d.DialContext(r.Context(), "unix", socketPath)
	if err != nil {
		http.Error(w, "desktop unavailable", http.StatusBadGateway)
		return
	}
	ServeConn(w, r, conn)
}

func valid(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		!websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "websocket required", http.StatusBadRequest)
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origin := r.Header.Values("Origin")
	if len(origin) != 1 || origin[0] != scheme+r.Host {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return false
	}
	return true
}

var upgrader = websocket.Upgrader{
	HandshakeTimeout: 5 * time.Second,
	ReadBufferSize:   4096,
	WriteBufferSize:  32768,
	Subprotocols:     []string{"binary"},
	// No WebSocket compression. noVNC and QEMU negotiate their own encoding.
}

// ServeConn takes ownership of conn on every path, including failed upgrades.
// conn may also be an already authorized connection to a private SSH tunnel.
func ServeConn(w http.ResponseWriter, r *http.Request, conn net.Conn) {
	if conn == nil {
		http.Error(w, "desktop unavailable", http.StatusBadGateway)
		return
	}
	defer conn.Close()
	if !valid(w, r) {
		return
	}
	ws, err := upgrader.Upgrade(w, r, http.Header{"Cache-Control": {"no-store"}})
	if err != nil {
		return
	}
	defer ws.Close()

	ws.SetReadLimit(1 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(readTimeout))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(readTimeout)) })

	// One reader and one writer per transport. No unbounded queues: slow
	// clients apply backpressure, then expire at the write deadline.
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		// Reuse one buffer for all key and pointer updates. Limit the copy
		// to Writer methods so net.Conn.ReadFrom cannot allocate per frame.
		buf := make([]byte, 4096)
		out := struct{ io.Writer }{conn}
		for {
			kind, payload, err := ws.NextReader()
			if err != nil {
				return
			}
			if kind != websocket.BinaryMessage {
				_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(
					websocket.CloseUnsupportedData, "binary RFB required"), time.Now().Add(time.Second))
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err = io.CopyBuffer(out, payload, buf); err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 64<<10)
		for {
			n, err := conn.Read(buf)
			if n != 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(writeTimeout))
				if ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(
					websocket.CloseNormalClosure, "desktop closed"), time.Now().Add(time.Second))
				return
			}
		}
	}()
	pings := time.NewTicker(pingPeriod)
	defer pings.Stop()
	for {
		select {
		case <-done:
			return
		case <-r.Context().Done():
			return
		case <-pings.C:
			if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				return
			}
		}
	}
}
