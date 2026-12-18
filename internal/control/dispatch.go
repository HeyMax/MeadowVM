package control

import (
	"net/http"
	"time"

	"meadowvm/internal/dispatch"
)

// Only main's private Unix listener sets RemoteAddr to local-cli. Never
// expose an arbitrary system disk import to a browser or gateway token.
func (a *API) receive(w http.ResponseWriter, r *http.Request) {
	if r.RemoteAddr != "local-cli" || r.Method != "POST" || a.Key == "" || !eq(r.Header.Get("Authorization"), "Bearer "+a.Key) ||
		!eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) || r.Header.Get("Content-Type") != "application/octet-stream" || a.dispatch == nil {
		fail(w, 403, "仅允许本机已认证的接收进程")
		return
	}
	ctrl := http.NewResponseController(w)
	end := time.Now().Add(2 * time.Hour)
	_ = ctrl.SetReadDeadline(end)
	_ = ctrl.SetWriteDeadline(end)
	// All failures have structured, non-sensitive codes. No raw errors from
	// qemu-img, local paths or SSH material are returned over the wire.
	ack, _ := dispatch.Receive(r.Context(), a.Cloud, http.MaxBytesReader(w, r.Body, 270<<30))
	send(w, 200, ack)
}
func (a *API) dispatchRoutes(w http.ResponseWriter, r *http.Request, owner string) {
	if a.dispatch == nil {
		fail(w, 503, "宿主机登记不可用，请检查本机配置")
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/dispatch":
		send(w, 200, map[string]any{"jobs": a.dispatch.Jobs(owner)})
	case r.Method == "POST" && r.URL.Path == "/api/dispatch/preview":
		var task dispatch.Task
		if body(r, &task) != nil {
			fail(w, 400, "请检查任务参数")
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(50 * time.Second))
		p, err := a.dispatch.Preview(r.Context(), owner, task)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 200, p)
	case r.Method == "POST" && r.URL.Path == "/api/dispatch/confirm":
		var x struct {
			ID     string `json:"id"`
			HostID string `json:"hostId"`
		}
		if body(r, &x) != nil || x.ID == "" || x.HostID == "" {
			fail(w, 400, "需要预览和目标宿主机")
			return
		}
		job, err := a.dispatch.Confirm(owner, x.ID, x.HostID)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 202, job)
	default:
		fail(w, 404, "未找到操作")
	}
}
