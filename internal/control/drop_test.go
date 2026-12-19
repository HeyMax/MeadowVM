package control

import (
	"bufio"
	"io"
	"meadowvm/internal/cloud"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDropManifest(t *testing.T) {
	const id = "v-010203040506"
	meta := `{"instanceId":"v-010203040506","createdAt":"2026-12-17T05:16:44.570358Z","files":[{"name":"开发 包.zip","size":3},{"name":"empty","size":0}]}`
	all := meta + "\n" + "a\x00b"
	rdr := bufio.NewReaderSize(strings.NewReader(all), maxDropHeader)
	h, e := parseDrop(rdr, id, int64(len(all)))
	data, _ := io.ReadAll(rdr)
	if e != nil || h.InstanceID != id || len(h.Files) != 2 || string(data) != "a\x00b" {
		t.Fatal(h, e, string(data))
	}
	for _, bad := range []string{meta, all + "x", all[:len(all)-1], strings.Replace(all, id, "v-010203040507", 1), strings.Replace(all, "empty", "..", 1), strings.Replace(all, "开发", "\xff", 1), strings.Repeat(" ", maxDropHeader) + all, strings.Replace(all, "empty", "autorun.inf", 1), strings.Replace(all, `"size":3`, `"path":"/tmp/abc","size":3`, 1)} {
		if _, err := parseDrop(bufio.NewReaderSize(strings.NewReader(bad), maxDropHeader), id, int64(len(bad))); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}
func TestDropRequestGuards(t *testing.T) {
	a := New(nil, "127.0.0.1:17942", cloud.Token(32))
	defer a.Close()
	session := a.exchange(a.ticket())
	for _, tc := range []struct {
		method, auth, csrf, media, content string
		status                             int
	}{
		{"POST", a.Key, a.csrf, "application/octet-stream", "", 403},
		{"POST", session, "", "application/octet-stream", "", 403},
		{"POST", session, a.csrf, "application/json", "{}", 400},
		{"POST", session, a.csrf, "application/octet-stream", "x", 400},
		{"DELETE", session, a.csrf, "application/json", `{"instanceId":"v-000000000099"}`, 403},
		{"GET", session, a.csrf, "", "", http.StatusMethodNotAllowed},
	} {
		r := httptest.NewRequest(tc.method, "http://"+a.Host+"/api/instances/v-000000000001/drop", strings.NewReader(tc.content))
		r.Header.Set("Authorization", "Bearer "+tc.auth)
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("X-MeadowVM-CSRF", tc.csrf)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(w.Code, tc.status)
		}
	}
}
