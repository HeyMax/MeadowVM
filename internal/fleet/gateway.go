package fleet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"meadowvm/web"
)

// A gateway is a distinct loopback browser origin for one verified peer.
// It does not use a local controller token, accept an arbitrary upstream,
// serve remote scripts, or expose the peer's administrative Unix socket.
type gateway struct {
	addr      string
	port      int
	server    *http.Server
	proxy     *httputil.ReverseProxy
	transport *http.Transport
	cancel    context.CancelFunc
	expires   *time.Timer
	mu        sync.Mutex
	tickets   map[[32]byte]time.Time
	sessions  map[[32]byte]time.Time
}

func (r *Registry) Open(ctx context.Context, id, desktop string) (string, error) {
	if desktop != "" && !validVM.MatchString(desktop) {
		return "", errors.New("无效的桌面目标")
	}
	h, n, err := r.probe(ctx, id, true)
	if err != nil {
		return "", err
	}
	if desktop != "" {
		ok := false
		for _, v := range h.Instances {
			if v.ID == desktop && v.Desktop && v.Status == "running" {
				ok = true
			}
		}
		if !ok {
			return "", errors.New("目标没有运行中的桌面，请刷新后重试")
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.hosts[id].NodeID != n.NodeID {
		return "", ErrUnknown
	}
	g := r.gates[id]
	if g == nil || g.port != n.Port {
		r.closeGate(id)
		g, err = newGateway(r.transport, h.Target, n.Port)
		if err != nil {
			return "", errors.New("无法打开本机临时控制台")
		}
		r.gates[id] = g
		g.expires = time.AfterFunc(12*time.Hour, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.gates[id] == g {
				r.closeGate(id)
			}
		})
	}
	if !g.remember(g.tickets, n.Ticket, 2*time.Minute) {
		return "", errors.New("待使用的控制台链接过多，请稍后重试")
	}
	address := "http://" + g.addr + "/#token=" + n.Ticket
	if desktop != "" {
		address += "&desktop=" + desktop
	}
	return address, nil
}
func (r *Registry) closeGate(id string) {
	if g := r.gates[id]; g != nil {
		delete(r.gates, id)
		g.expires.Stop()
		g.cancel()
		g.transport.CloseIdleConnections()
		_ = g.server.Close()
	}
}
func (g *gateway) remember(store map[[32]byte]time.Time, value string, ttl time.Duration) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	for k, until := range store {
		if !now.Before(until) {
			delete(store, k)
		}
	}
	if len(store) >= 128 || len(value) != 64 {
		return false
	}
	store[sha256.Sum256([]byte(value))] = now.Add(ttl)
	return true
}
func (g *gateway) allows(store map[[32]byte]time.Time, value string, once bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := sha256.Sum256([]byte(value))
	until := store[key]
	if once {
		delete(store, key)
	}
	return time.Now().Before(until)
}

func newGateway(ssh Connector, target Target, port int) (*gateway, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(context.Background())
	g := &gateway{addr: l.Addr().String(), port: port, cancel: cancel, tickets: map[[32]byte]time.Time{}, sessions: map[[32]byte]time.Time{}}
	dest := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port)}
	g.transport = &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != dest.Host || ctx.Err() != nil || life.Err() != nil {
				return nil, ErrUnknown
			}
			return ssh.Dial(life, target, port)
		},
		DisableCompression: true, MaxConnsPerHost: 8, MaxIdleConnsPerHost: 3, IdleConnTimeout: 30 * time.Second,
		ResponseHeaderTimeout: 85 * time.Second,
	}
	g.proxy = &httputil.ReverseProxy{
		Transport: g.transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(dest)
			p.Out.Host = dest.Host
			if p.In.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", "http://"+dest.Host)
			}
			for _, h := range []string{"Cookie", "Referer", "Proxy-Authorization", "Accept-Encoding"} {
				p.Out.Header.Del(h)
			}
			p.Out.Header.Set("X-MeadowVM-Remote", "1")
		},
		ModifyResponse: g.filter,
		ErrorLog:       log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			gatewayError(w, 502, "远端连接中断，请在宿主机页刷新或重新打开")
		},
	}
	g.server = &http.Server{Handler: g, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = g.server.Serve(l) }()
	return g, nil
}
func gatewayError(w http.ResponseWriter, status int, s string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": s})
}
func (g *gateway) filter(res *http.Response) error {
	res.Header.Del("Set-Cookie")
	res.Header.Del("Location")
	res.Header.Del("Clear-Site-Data")
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return ErrIdentity
	}
	if res.Request.URL.Path == "/api/session" && res.StatusCode == 200 {
		raw, e := io.ReadAll(io.LimitReader(res.Body, 2049))
		res.Body.Close()
		var reply struct {
			AccessToken string `json:"accessToken"`
		}
		if e != nil || len(raw) > 2048 || json.Unmarshal(raw, &reply) != nil || !g.remember(g.sessions, reply.AccessToken, 12*time.Hour) {
			return ErrIdentity
		}
		res.Body = io.NopCloser(bytes.NewReader(raw))
	}
	return nil
}
func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws://"+g.addr+"; img-src 'self' data:; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'none'")
	path := r.URL.Path
	origin := r.Header.Get("Origin")
	if r.Host != g.addr || len(r.Header.Values("Origin")) > 1 || (origin != "" && origin != "http://"+g.addr) ||
		(r.Header.Get("Sec-Fetch-Site") == "cross-site" && path != "/") || r.URL.IsAbs() || r.URL.RawPath != "" || strings.Contains(path, "..") {
		gatewayError(w, 403, "仅允许本机同源访问")
		return
	}
	if !strings.HasPrefix(path, "/api/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.NotFound(w, r)
			return
		}
		if path == "/" {
			path = "/index.html"
		}
		switch path {
		case "/index.html", "/app.js", "/style.css", "/mark.svg", "/viewer.js", "/agents.css", "/agents.js", "/meadow.css", "/meadow.js", "/fleet.css", "/fleet.js":
			b, e := web.Assets.ReadFile(path[1:])
			if e != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", mime.TypeByExtension(path[strings.LastIndexByte(path, '.'):]))
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.Method == "POST" && path == "/api/session" {
		data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		var login struct {
			Token string `json:"token"`
		}
		if e != nil || json.Unmarshal(data, &login) != nil || !g.allows(g.tickets, login.Token, true) {
			gatewayError(w, 401, "一次性链接已失效")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
	} else if strings.HasPrefix(path, "/api/desktop/") {
		if r.Method != "GET" || origin != "http://"+g.addr || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			gatewayError(w, 403, "桌面需要同源连接")
			return
		}
	} else {
		value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !g.allows(g.sessions, value, false) {
			gatewayError(w, 401, "请重新打开远端控制台")
			return
		}
		if path == "/api/hosts" && r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"hosts":[],"remote":true}`)
			return
		}
		if path == "/api/hosts" || strings.HasPrefix(path, "/api/hosts/") || path == "/api/ticket" || path == "/api/macos/open" || r.Header.Get("Upgrade") != "" {
			gatewayError(w, 403, "远端控制台不能添加其他宿主机或在宿主机上打开本地窗口")
			return
		}
	}
	g.proxy.ServeHTTP(w, r)
}
