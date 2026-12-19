package control

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"meadowvm/internal/images"
)

const maxDropHeader = 64 << 10

type dropHeader struct {
	InstanceID string            `json:"instanceId"`
	CreatedAt  time.Time         `json:"createdAt"`
	Files      []images.DropFile `json:"files"`
}

func parseDrop(in *bufio.Reader, id string, length int64) (dropHeader, error) {
	var h dropHeader
	invalid := errors.New("文件清单不匹配，请重新选择文件")
	line, err := in.ReadSlice('\n')
	if err != nil || !utf8.Valid(line) {
		return h, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(&h) != nil || dec.Decode(new(any)) != io.EOF || h.InstanceID != id || h.CreatedAt.IsZero() {
		return h, invalid
	}
	if err := images.ValidateDrop(h.Files); err != nil {
		return h, err
	}
	total := int64(len(line))
	for _, f := range h.Files {
		total += f.Size
	}
	if total != length {
		return h, invalid
	}
	return h, nil
}

// The scoped browser session chooses one running desktop. An agent or CLI
// inventory grant cannot read files on the host or attach arbitrary media.
func (a *API) drop(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !a.allowed(key) || !eq(r.Header.Get("X-MeadowVM-CSRF"), a.csrf) {
		fail(w, 403, "请从已登录的桌面发送文件")
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/instances/"), "/drop")
	if id == "" || strings.Contains(id, "/") || r.URL.RawQuery != "" {
		fail(w, 400, "无效的目标")
		return
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch r.Method {
	case http.MethodPost:
		if typ != "application/octet-stream" || r.ContentLength < 1 || r.ContentLength > (2<<30)+maxDropHeader {
			fail(w, 400, "每次最多传输 2 GiB，需提供准确的文件长度")
			return
		}
		ctl := http.NewResponseController(w)
		_ = ctl.SetReadDeadline(time.Now().Add(30 * time.Minute))
		_ = ctl.SetWriteDeadline(time.Now().Add(31 * time.Minute))
		src := bufio.NewReaderSize(http.MaxBytesReader(w, r.Body, r.ContentLength), maxDropHeader)
		h, e := parseDrop(src, id, r.ContentLength)
		if e != nil {
			fail(w, 400, e.Error())
			return
		}
		if e = a.Cloud.Drop(r.Context(), id, h.CreatedAt, h.Files, src); e != nil {
			fail(w, 409, e.Error())
			return
		}
	case http.MethodDelete:
		var confirm struct {
			InstanceID string `json:"instanceId"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 512)
		if typ != "application/json" || body(r, &confirm) != nil || confirm.InstanceID != id {
			fail(w, 403, "请核对要弹出文件盘的云主机")
			return
		}
		if e := a.Cloud.EjectDrop(r.Context(), id); e != nil {
			fail(w, 409, e.Error())
			return
		}
	default:
		fail(w, 405, "不支持的文件操作")
		return
	}
	send(w, 200, map[string]bool{"ok": true})
}
