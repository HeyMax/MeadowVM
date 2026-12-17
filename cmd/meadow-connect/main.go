// MeadowVM Connect bridges one approved Mac's current screen to a local
// browser. The SSH client owns authentication and host key verification.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"meadowvm/internal/display"
	"meadowvm/web"
)

//go:embed ui/*
var assets embed.FS
var userPattern = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9._-]{0,63}$")
var labelPattern = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
var digits = regexp.MustCompile("^[0-9.]+$")

func validHost(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	if ip, e := netip.ParseAddr(s); e == nil {
		return ip.Zone() == ""
	}
	if digits.MatchString(s) {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !labelPattern.MatchString(part) {
			return false
		}
	}
	return true
}
func random() string {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return hex.EncodeToString(key)
}

type request struct {
	Host string `json:"host"`
	User string `json:"user"`
}
type session struct {
	conn    net.Conn
	cancel  context.CancelFunc
	ticket  string
	expires time.Time
}
type app struct {
	host, key string
	mu        sync.Mutex
	current   *session
	dial      func(context.Context, request) (net.Conn, error)
}

func (s *app) closeLocked() {
	if s.current != nil {
		s.current.cancel()
		if s.current.conn != nil {
			s.current.conn.Close()
		}
		s.current = nil
	}
}
func (s *app) end(current *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current == nil || s.current == current {
		s.closeLocked()
	}
}
func (s *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; img-src 'self' data:; connect-src 'self' ws://"+s.host)
	path := r.URL.Path
	reject := func(code int, msg string) {
		h.Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	if r.Host != s.host || r.URL.RawQuery != "" || r.URL.ForceQuery {
		reject(403, "本机请求无效")
		return
	}
	if r.Method == "GET" {
		var data []byte
		switch path {
		case "/":
			data, _ = assets.ReadFile("ui/index.html")
			path = "index.html"
		case "/app.js", "/style.css":
			data, _ = assets.ReadFile("ui" + path)
		case "/viewer.js", "/mark.svg":
			data, _ = web.Assets.ReadFile(path[1:])
		}
		if data != nil {
			h.Set("Content-Type", mime.TypeByExtension(filepath.Ext(path)))
			_, _ = w.Write(data)
			return
		}
	}
	if r.Header.Get("Origin") != "http://"+s.host || len(r.Header.Values("Origin")) != 1 {
		reject(403, "请从伴侣窗口打开")
		return
	}
	if r.Method == "GET" && strings.HasPrefix(path, "/api/desktop/") {
		token := strings.TrimPrefix(path, "/api/desktop/")
		s.mu.Lock()
		cur := s.current
		if cur == nil || cur.conn == nil || cur.ticket == "" || time.Now().After(cur.expires) || subtle.ConstantTimeCompare([]byte(token), []byte(cur.ticket)) != 1 {
			s.mu.Unlock()
			reject(401, "会话已失效")
			return
		}
		cur.ticket = ""
		c := cur.conn
		s.mu.Unlock()
		defer s.end(cur)
		display.ServeConn(w, r, c)
		return
	}
	if r.Method != "POST" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.key)) != 1 {
		reject(401, "登录已失效")
		return
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		reject(415, "需要 JSON")
		return
	}
	h.Set("Content-Type", "application/json")
	if path == "/disconnect" {
		s.end(nil)
		_, _ = io.WriteString(w, "{}")
		return
	}
	if path != "/connect" {
		reject(404, "接口不存在")
		return
	}
	var dest request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&dest) != nil || dec.Decode(new(any)) != io.EOF || !validHost(dest.Host) || !userPattern.MatchString(dest.User) {
		reject(400, "请检查 Mac 地址和用户名")
		return
	}
	s.mu.Lock()
	if s.current != nil {
		s.mu.Unlock()
		reject(409, "请断开当前连接后重试")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cur := &session{cancel: cancel}
	s.current = cur
	s.mu.Unlock()
	timeout := time.AfterFunc(88*time.Second, cancel)
	abort := context.AfterFunc(r.Context(), cancel)
	c, e := s.dial(ctx, dest)
	timeout.Stop()
	abort()
	if e != nil || ctx.Err() != nil {
		if c != nil {
			c.Close()
		}
		s.end(cur)
		reject(502, "SSH 未就绪。请检查伴侣终端、主机密钥、远程登录和屏幕共享。")
		return
	}
	s.mu.Lock()
	if s.current != cur {
		s.mu.Unlock()
		c.Close()
		reject(409, "已取消连接")
		return
	}
	ticket := random()
	cur.conn = c
	cur.ticket = ticket
	cur.expires = time.Now().Add(20 * time.Second)
	s.mu.Unlock()
	time.AfterFunc(21*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if cur == s.current && cur.ticket != "" {
			s.closeLocked()
		}
	})
	if e = json.NewEncoder(w).Encode(map[string]string{"ticket": ticket}); e != nil {
		s.end(cur)
	}
}

type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b buffered) Read(p []byte) (int, error) { return b.r.Read(p) }
func sshDial(ctx context.Context, dest request) (net.Conn, error) {
	// -W carries the RFB stream over SSH stdio. No host LAN port is opened.
	exe := "ssh"
	if runtime.GOOS == "windows" {
		exe = filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe")
	}
	cmd := exec.CommandContext(ctx, exe, "-F", "none", "-T", "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "StrictHostKeyChecking=ask", "-o", "ConnectTimeout=12", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-W", "127.0.0.1:5900", "-l", dest.User, dest.Host)
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	endpoint, pipe := net.Pipe()
	go func() { defer input.Close(); _, _ = io.Copy(input, pipe) }()
	go func() { _, _ = io.Copy(pipe, output); pipe.Close(); _ = cmd.Wait() }()
	context.AfterFunc(ctx, func() { pipe.Close(); endpoint.Close(); input.Close(); output.Close() })
	buf := bufio.NewReader(endpoint)
	hello, e := buf.Peek(12)
	if e != nil || !strings.HasPrefix(string(hello), "RFB ") {
		endpoint.Close()
		return nil, errors.New("screen sharing not ready")
	}
	return buffered{endpoint, buf}, nil
}
func main() {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	a := &app{host: listener.Addr().String(), key: random(), dial: sshDial}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 100 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go func() { <-stop.Done(); a.end(nil); server.Close() }()
	link := "http://" + a.host + "/#token=" + a.key
	fmt.Println("MeadowVM Connect · 保留此窗口以完成 SSH 身份验证。使用 Ctrl+C 断开并退出。")
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", link)
	case "darwin":
		cmd = exec.Command("/usr/bin/open", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	if e = cmd.Start(); e != nil {
		fmt.Fprintln(os.Stderr, "无法打开浏览器，请检查默认浏览器设置。")
		return
	}
	go cmd.Wait()
	if e = server.Serve(listener); e != nil && !errors.Is(e, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, e)
	}
}
