package control

import (
	"errors"
	"net/http"
	"strings"

	"meadowvm/internal/dispatch"
	"meadowvm/internal/fleet"
)

func (a *API) EnableFleet(dir string) error {
	reg, err := fleet.New(dir, fleet.SSH{})
	if err == nil {
		a.fleet = reg
		a.dispatch = dispatch.New(a.Cloud, reg)
	}
	return err
}
func (a *API) hosts(w http.ResponseWriter, r *http.Request, admin bool) {
	path := r.URL.Path
	if r.Header.Get("X-MeadowVM-Remote") == "1" {
		if path == "/api/hosts" && r.Method == "GET" {
			send(w, 200, map[string]any{"hosts": []fleet.Host{}, "remote": true})
			return
		}
		fail(w, 403, "请返回本机控制台管理宿主机")
		return
	}
	if admin {
		fail(w, 403, "请在本机控制台管理宿主机")
		return
	}
	if a.fleet == nil {
		fail(w, 503, "连接记录不可用，请检查本机登记文件和权限")
		return
	}
	var value any
	var err error
	switch {
	case path == "/api/hosts" && r.Method == "GET":
		value = map[string]any{"hosts": a.fleet.List(), "remote": false}
	case path == "/api/hosts" && r.Method == "POST":
		var t fleet.Target
		if body(r, &t) != nil {
			fail(w, 400, "请检查宿主机连接信息")
			return
		}
		value, err = a.fleet.Add(r.Context(), t)
	default:
		id, action, _ := strings.Cut(strings.TrimPrefix(path, "/api/hosts/"), "/")
		switch {
		case id != "" && r.Method == "DELETE" && action == "":
			err = a.fleet.Remove(id)
			value = map[string]bool{"ok": err == nil}
		case r.Method == "POST" && action == "refresh":
			value, err = a.fleet.Refresh(r.Context(), id)
		case r.Method == "POST" && action == "open":
			var params struct {
				InstanceID string `json:"instanceId"`
			}
			if body(r, &params) != nil {
				fail(w, 400, "请检查目标实例")
				return
			}
			var link string
			link, err = a.fleet.Open(r.Context(), id, params.InstanceID)
			value = map[string]string{"url": link}
		default:
			err = fleet.ErrUnknown
		}
	}
	if err != nil {
		code := 409
		if errors.Is(err, fleet.ErrUnknown) {
			code = 404
		}
		fail(w, code, err.Error())
		return
	}
	send(w, 200, value)
}
