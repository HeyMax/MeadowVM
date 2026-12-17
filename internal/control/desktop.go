package control

import (
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/display"
)

type desktopGrant struct {
	ID      string
	Expires time.Time
}

func (a *API) grant(id string) (string, error) {
	if _, err := a.Cloud.Console(id); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, v := range a.desktops {
		if !now.Before(v.Expires) {
			delete(a.desktops, k)
		}
	}
	if len(a.desktops) >= 64 {
		return "", errors.New("未使用的桌面票据过多，请稍后重试")
	}
	ticket := cloud.Token(32)
	a.desktops[ticket] = desktopGrant{ID: id, Expires: now.Add(20 * time.Second)}
	return ticket, nil
}
func (a *API) desktop(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+a.Host || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		fail(w, 403, "需要同源桌面连接")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/api/desktop/")
	a.mu.Lock()
	grant, ok := a.desktops[key]
	delete(a.desktops, key)
	a.mu.Unlock()
	if !ok || !time.Now().Before(grant.Expires) {
		fail(w, 401, "桌面票据无效或已过期")
		return
	}
	socket, err := a.Cloud.Console(grant.ID)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	display.Serve(w, r, socket)
}
func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/octet-stream" {
		fail(w, 415, "需要 ISO 文件流")
		return
	}
	if r.ContentLength <= 0 || r.ContentLength > cloud.MaxISO {
		fail(w, 413, "需要已知大小的 ISO，最大 12 GiB")
		return
	}
	if !eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) {
		fail(w, 403, "请重新打开控制台")
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Now().Add(30 * time.Minute))
	_ = ctrl.SetWriteDeadline(time.Now().Add(31 * time.Minute))
	name := r.URL.Query().Get("name")
	windows := r.URL.Query().Get("windows")
	if windows != "true" && windows != "false" {
		fail(w, 400, "请选择目标系统")
		return
	}
	item, err := a.Cloud.Import(r.Context(), name, windows == "true", r.ContentLength, http.MaxBytesReader(w, r.Body, cloud.MaxISO))
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	send(w, 201, item)
}
