// Package control exposes a loopback-only management API. A fresh one-time
// login ticket is exchanged for an in-tab bearer; cookies are never used.
package control

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
	"meadowvm/internal/meadow"
	"meadowvm/internal/vm"
	"meadowvm/web"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

type API struct {
	fleet             *fleet.Registry
	batches           *batchService
	agents            agentHub
	mac               macGuest
	assistant         *meadow.Assistant
	desktops          map[string]desktopGrant
	Host, Key         string
	Cloud             *cloud.Manager
	mu                sync.Mutex
	tickets, sessions map[string]time.Time
	csrf              string
}

func New(c *cloud.Manager, host, key string) *API {
	return &API{batches: newBatches(c), assistant: meadow.New(c), desktops: map[string]desktopGrant{}, Host: host, Cloud: c, Key: key, csrf: cloud.Token(24), tickets: map[string]time.Time{}, sessions: map[string]time.Time{}}
}
func (a *API) issue(store map[string]time.Time, d time.Duration) string {
	now := time.Now()
	for key, exp := range store {
		if now.After(exp) {
			delete(store, key)
		}
	}
	if len(store) >= 128 {
		var oldest string
		for k := range store {
			if oldest == "" || store[k].Before(store[oldest]) {
				oldest = k
			}
		}
		delete(store, oldest)
	}
	value := cloud.Token(32)
	store[value] = now.Add(d)
	return value
}
func (a *API) ticket() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.issue(a.tickets, 2*time.Minute)
}
func (a *API) exchange(t string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	expires := a.tickets[t]
	delete(a.tickets, t)
	if !time.Now().Before(expires) {
		return ""
	}
	return a.issue(a.sessions, 12*time.Hour)
}
func (a *API) allowed(t string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.sessions[t])
}
func eq(a, b string) bool { return b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func send(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, code int, s string) { send(w, code, map[string]string{"error": s}) }
func body(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if e := dec.Decode(v); e != nil {
		return errors.New("请求参数无效")
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("只能提交一个请求对象")
	}
	return nil
}
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws://"+a.Host+"; img-src 'self' data:")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if r.Host != a.Host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+a.Host) || r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.URL.Path != "/" {
		fail(w, 403, "只允许来自本机控制台的请求")
		return
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/desktop/") {
		a.desktop(w, r)
		return
	}
	if !strings.HasPrefix(p, "/api/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method", 405)
			return
		}
		if p == "/" {
			p = "/index.html"
		}
		switch p {
		case "/index.html", "/style.css", "/app.js", "/viewer.js", "/mark.svg", "/meadow.css", "/meadow.js", "/agents.js", "/agents.css", "/fleet.js", "/fleet.css":
		default:
			http.NotFound(w, r)
			return
		}
		b, err := web.Assets.ReadFile(p[1:])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", mime.TypeByExtension(p[strings.LastIndex(p, "."):]))
		_, _ = w.Write(b)
		return
	}
	if r.Method == "POST" && strings.HasPrefix(p, "/api/images/") && strings.HasSuffix(p, "/import") {
		a.importImage(w, r)
		return
	}
	if r.Method == "POST" && strings.HasPrefix(p, "/api/instances/") && strings.HasSuffix(p, "/payload") {
		if !a.authorized(r) || !eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) {
			fail(w, 403, "需要有效会话")
			return
		}
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/octet-stream" || r.ContentLength <= 0 || r.ContentLength > 2<<30 {
			fail(w, 400, "需要已知大小的 ZIP 文件，最大 2 GiB")
			return
		}
		ctl := http.NewResponseController(w)
		_ = ctl.SetReadDeadline(time.Now().Add(15 * time.Minute))
		_ = ctl.SetWriteDeadline(time.Now().Add(16 * time.Minute))
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/api/instances/"), "/payload")
		if e := a.Cloud.Payload(r.Context(), id, r.ContentLength, http.MaxBytesReader(w, r.Body, 2<<30)); e != nil {
			fail(w, 409, e.Error())
			return
		}
		send(w, 200, map[string]bool{"ok": true})
		return
	}
	if p == "/api/media" && r.Method == "POST" {
		auth := r.Header.Get("Authorization")
		key, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || (!eq(key, a.Key) && !a.allowed(key)) {
			fail(w, 401, "需要有效会话")
			return
		}
		a.upload(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.Method != "GET" {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			fail(w, 415, "需要 application/json")
			return
		}
	}
	if p == "/api/session" && r.Method == "POST" {
		var q struct {
			Token string `json:"token"`
		}
		if body(r, &q) != nil {
			fail(w, 400, "无效登录请求")
			return
		}
		val := a.exchange(q.Token)
		if val == "" {
			fail(w, 401, "链接失效，请运行 meadowvm open")
			return
		}
		send(w, 200, map[string]any{"accessToken": val, "ok": true})
		return
	}
	auth := r.Header.Get("Authorization")
	bearer, _ := strings.CutPrefix(auth, "Bearer ")
	admin := strings.HasPrefix(auth, "Bearer ") && eq(bearer, a.Key)
	if !admin && (!strings.HasPrefix(auth, "Bearer ") || !a.allowed(bearer)) {
		fail(w, 401, "请运行 meadowvm open 打开控制台")
		return
	}
	if p == "/api/ticket" && r.Method == "POST" && admin {
		send(w, 200, map[string]string{"token": a.ticket()})
		return
	}
	if r.Method != "GET" && !eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) {
		fail(w, 403, "校验失败，请重新打开控制台")
		return
	}
	switch {
	case p == "/api/hosts" || strings.HasPrefix(p, "/api/hosts/"):
		a.hosts(w, r, admin)
		return
	case p == "/api/batches" || strings.HasPrefix(p, "/api/batches/"):
		if admin {
			fail(w, 403, "批量操作需要在控制台确认")
			return
		}
		a.batches.serve(w, r, ownerKey(bearer))
		return
	case p == "/api/agents" || strings.HasPrefix(p, "/api/agents/"):
		a.agentRoutes(w, r, admin)
		return
	case p == "/api/windows-driver" && r.Method == "POST":
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(80 * time.Second))
		disc, e := a.Cloud.PrepareNetKVM(r.Context())
		if e != nil {
			fail(w, 409, e.Error())
			return
		}
		send(w, 200, disc)
		return
	case p == "/api/secure-boot" && r.Method == "POST":
		if e := a.Cloud.PrepareSecureBoot(); e != nil {
			fail(w, 409, e.Error())
			return
		}
		send(w, 202, map[string]bool{"ok": true})
		return
	case p == "/api/meadow" || strings.HasPrefix(p, "/api/meadow/"):
		a.conversation(w, r, ownerKey(bearer))
		return
	case r.Method == "GET" && p == "/api/macos" && r.Header.Get("X-MeadowVM-Remote") == "1":
		send(w, 200, macState{Reason: "请在远端 Mac 本机使用原生面板。"})
		return
	case r.Method == "GET" && p == "/api/macos":
		send(w, 200, a.mac.status())
		return
	case r.Method == "POST" && p == "/api/macos/open":
		if e := a.mac.open(); e != nil {
			fail(w, 409, e.Error())
			return
		}
		send(w, 200, map[string]bool{"ok": true})
		return
	case r.Method == "GET" && p == "/api/events":
		values, e := a.Cloud.Events()
		if e != nil {
			fail(w, 500, e.Error())
			return
		}
		send(w, 200, map[string]any{"events": values})
		return
	case strings.HasPrefix(p, "/api/volumes"):
		a.volume(w, r)
		return
	case r.Method == "GET" && p == "/api/state":
		s := a.Cloud.State()
		s.CSRF = a.csrf
		s.Remote = r.Header.Get("X-MeadowVM-Remote") == "1"
		send(w, 200, s)
		return
	case r.Method == "POST" && p == "/api/instances":
		var req cloud.Request
		if err := body(r, &req); err != nil {
			fail(w, 400, err.Error())
			return
		}
		v, err := a.Cloud.Create(req)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 202, v)
		return
	}
	parts := strings.Split(strings.TrimPrefix(p, "/api/"), "/")
	if len(parts) < 2 || parts[1] == "" {
		fail(w, 404, "接口不存在")
		return
	}
	id := parts[1]
	err := cloud.ErrMissing
	if parts[0] == "media" && len(parts) == 2 && r.Method == "DELETE" {
		err = a.Cloud.DeleteMedia(id)
	}
	if parts[0] == "images" && len(parts) == 2 && r.Method == "DELETE" {
		err = a.Cloud.RemoveImage(id)
	}
	if parts[0] == "images" && len(parts) == 3 && parts[2] == "verify" && r.Method == "POST" {
		err = a.Cloud.Verify(id)
	}
	if parts[0] == "images" && len(parts) == 3 && parts[2] == "download" && r.Method == "POST" {
		err = a.Cloud.Download(id)
	}
	if parts[0] == "backups" {
		if len(parts) == 2 && r.Method == "DELETE" {
			err = a.Cloud.ManageBackup(id, "delete")
		}
		if len(parts) == 3 && parts[2] == "restore" && r.Method == "POST" {
			err = a.Cloud.ManageBackup(id, "restore")
		}
	}
	if parts[0] == "instances" {
		switch {
		case len(parts) == 3 && parts[2] == "input" && r.Method == "POST" && admin && r.RemoteAddr == "local-cli":
			var input vm.Input
			if e := body(r, &input); e != nil {
				fail(w, 400, e.Error())
				return
			}
			err = a.Cloud.Input(r.Context(), id, input)
		case len(parts) == 3 && parts[2] == "payload" && r.Method == "DELETE":
			err = a.Cloud.Payload(r.Context(), id, 0, nil)
		case len(parts) == 3 && parts[2] == "screenshot" && r.Method == "POST":
			png, e := a.Cloud.Shot(r.Context(), id)
			if e != nil {
				fail(w, 409, e.Error())
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
			return
		case len(parts) == 3 && parts[2] == "desktop" && r.Method == "POST":
			key, e := a.grant(id)
			if e != nil {
				fail(w, 409, e.Error())
				return
			}
			send(w, 200, map[string]string{"ticket": key})
			return
		case len(parts) == 3 && parts[2] == "setup" && r.Method == "POST":
			err = a.Cloud.RetrySetup(id)
		case len(parts) == 3 && parts[2] == "eject" && r.Method == "POST":
			err = a.Cloud.Eject(id)
		case len(parts) == 3 && parts[2] == "backups" && r.Method == "POST":
			var req struct {
				Name string `json:"name"`
			}
			if e := body(r, &req); e != nil {
				fail(w, 400, e.Error())
				return
			}
			err = a.Cloud.Backup(id, req.Name)
		case len(parts) == 2 && r.Method == "PATCH":
			var req cloud.Config
			if e := body(r, &req); e != nil {
				fail(w, 400, e.Error())
				return
			}
			err = a.Cloud.Configure(id, req)
		case len(parts) == 2 && r.Method == "DELETE":
			err = a.Cloud.Action(id, "delete")
		case len(parts) == 3 && parts[2] == "log" && r.Method == "GET":
			var value string
			value, err = a.Cloud.Log(id)
			if err == nil {
				send(w, 200, map[string]string{"log": value})
				return
			}
		case len(parts) == 3 && parts[2] == "snapshots" && r.Method == "POST":
			var input struct {
				Name string `json:"name"`
			}
			if e := body(r, &input); e != nil {
				fail(w, 400, e.Error())
				return
			}
			err = a.Cloud.Snapshot(id, "create", input.Name)
		case len(parts) == 4 && parts[2] == "snapshots" && r.Method == "DELETE":
			err = a.Cloud.Snapshot(id, "delete", parts[3])
		case len(parts) == 5 && parts[2] == "snapshots" && parts[4] == "restore" && r.Method == "POST":
			err = a.Cloud.Snapshot(id, "restore", parts[3])
		case len(parts) == 3 && r.Method == "POST":
			switch parts[2] {
			case "start-online":
				var consent struct {
					Confirmed string `json:"confirmInstance"`
				}
				if admin || body(r, &consent) != nil || consent.Confirmed != id {
					fail(w, 403, "请在控制台确认联网启动的目标")
					return
				}
				err = a.Cloud.Action(id, "start-online")
			case "stop-setup":
				var consent struct {
					Confirmed string `json:"confirmInstance"`
				}
				if admin || body(r, &consent) != nil || consent.Confirmed != id {
					fail(w, 403, "请在控制台确认目标安装程序")
					return
				}
				err = a.Cloud.Action(id, "stop-setup")
			case "start", "stop", "force-stop", "restart":
				err = a.Cloud.Action(id, parts[2])
			}
		}
	}
	if err != nil {
		code := 409
		if errors.Is(err, cloud.ErrMissing) {
			code = 404
		}
		fail(w, code, fmt.Sprint(err))
		return
	}
	send(w, 202, map[string]bool{"ok": true})
}

func (a *API) volume(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	var req struct {
		Name     string `json:"name"`
		Size     int    `json:"sizeGiB"`
		Instance string `json:"instanceId"`
	}
	op, id := "", ""
	if parts[0] == "volumes" {
		if len(parts) == 1 && r.Method == "POST" {
			op = "create"
		}
		if len(parts) == 2 && r.Method == "DELETE" {
			op = "delete"
			id = parts[1]
		}
		if len(parts) == 3 && r.Method == "POST" && (parts[2] == "attach" || parts[2] == "detach" || parts[2] == "resize") {
			op = parts[2]
			id = parts[1]
		}
	}
	if op == "" {
		fail(w, 404, "无效云盘请求")
		return
	}
	if r.Method == "POST" && op != "detach" {
		if e := body(r, &req); e != nil {
			fail(w, 400, e.Error())
			return
		}
	}
	v, e := a.Cloud.Volume(op, id, req.Name, req.Instance, req.Size)
	if e != nil {
		fail(w, 409, e.Error())
		return
	}
	send(w, 200, v)
}

func (a *API) authorized(r *http.Request) bool {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && (eq(key, a.Key) || a.allowed(key))
}
