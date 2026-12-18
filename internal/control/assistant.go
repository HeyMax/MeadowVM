package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"meadowvm/internal/meadow"
	"mime"
	"net/http"
	"strings"
	"time"
)

func ownerKey(bearer string) string {
	b := sha256.Sum256([]byte(bearer))
	return hex.EncodeToString(b[:])
}
func (a *API) conversation(w http.ResponseWriter, r *http.Request, owner string) {
	var result meadow.Reply
	var err error
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/api/meadow":
		providers := meadow.Providers()
		preferred := "local"
		for _, p := range providers {
			if p.Available && (p.ID == "tiny" || p.ID == "apple") {
				preferred = p.ID
				break
			}
		}
		send(w, 200, map[string]any{"providers": providers, "default": preferred})
		return
	case r.Method == "POST" && path == "/api/meadow/chat":
		var req meadow.Message
		if body(r, &req) != nil {
			fail(w, 400, "请发送一条有效需求")
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(78 * time.Second))
		ctx, cancel := context.WithTimeout(r.Context(), 72*time.Second)
		defer cancel()
		result, err = a.assistant.Chat(ctx, owner, req)
	case r.Method == "POST" && (path == "/api/meadow/confirm" || path == "/api/meadow/cancel"):
		var d meadow.Decision
		if body(r, &d) != nil {
			fail(w, 400, "请选择有效的方案")
			return
		}
		result, err = a.assistant.Decision(owner, d, path == "/api/meadow/confirm")
	case r.Method == "GET" && strings.HasPrefix(path, "/api/meadow/jobs/"):
		result, err = a.assistant.Status(owner, strings.TrimPrefix(path, "/api/meadow/jobs/"))
	default:
		fail(w, 404, "没有此操作")
		return
	}
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	send(w, 200, result)
}
func (a *API) importImage(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(r) || !eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) {
		fail(w, 403, "需要有效会话")
		return
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/octet-stream" || r.ContentLength <= 0 || r.ContentLength > 12<<30 {
		fail(w, 415, "请使用原始 QCOW2 文件流")
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/images/"), "/import")
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Now().Add(30 * time.Minute))
	_ = ctrl.SetWriteDeadline(time.Now().Add(31 * time.Minute))
	if e := a.Cloud.ImportImage(r.Context(), id, r.ContentLength, http.MaxBytesReader(w, r.Body, r.ContentLength)); e != nil {
		fail(w, 409, e.Error())
		return
	}
	send(w, 200, map[string]bool{"ok": true})
}
func (a *API) Close() {
	if a.dispatch != nil {
		a.dispatch.Close()
	}
	if a.fleet != nil {
		a.fleet.Close()
	}
	a.batches.close()
	a.assistant.Close()
}
