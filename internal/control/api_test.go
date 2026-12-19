package control

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"meadowvm/internal/cloud"
)

func TestSessionBoundary(t *testing.T) {
	m, e := cloud.Open(t.TempDir() + "/private")
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	a := New(m, "127.0.0.1:17942", cloud.Token(32))
	test := func(method, url, token, csrf, body string, code int, edit func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+a.Host+url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if csrf != "" {
			req.Header.Set("X-MeadowVM-CSRF", csrf)
		}
		if edit != nil {
			edit(req)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if code != w.Code {
			t.Fatalf("%s %s: got %d wanted %d %s", method, url, w.Code, code, w.Body.String())
		}
		if bytes.Contains(w.Body.Bytes(), []byte(a.Key)) {
			t.Error("master key leaked")
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Error("unsafe headers")
		}
		return w
	}
	test("GET", "/", "", "", "", 200, nil)
	test("GET", "/api/state", "", "", "", 401, nil)
	test("GET", "/api/state", a.Key, "", "", 403, func(r *http.Request) { r.Host = "example.com" })
	test("GET", "/api/state", a.Key, "", "", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	test("GET", "/api/state", a.Key, "", "", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	test("GET", "/app.js/../instance.json", "", "", "", 404, nil)
	test("POST", "/api/session", "", "", "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	b, _ := json.Marshal(map[string]string{"token": a.ticket()})
	w := test("POST", "/api/session", "", "", string(b), 200, nil)
	test("POST", "/api/session", "", "", string(b), 401, nil)
	var s struct{ AccessToken string }
	if json.Unmarshal(w.Body.Bytes(), &s) != nil || s.AccessToken == "" {
		t.Fatal("empty session")
	}
	test("POST", "/api/ticket", s.AccessToken, a.csrf, "{}", 404, nil)
	test("POST", "/internal/receive", a.Key, a.csrf, "{}", 403, func(r *http.Request) { r.Header.Set("Content-Type", "application/octet-stream") })
	test("POST", "/internal/receive", s.AccessToken, a.csrf, "{}", 403, func(r *http.Request) {
		r.RemoteAddr = "local-cli"
		r.Header.Set("Content-Type", "application/octet-stream")
	})
	test("GET", "/api/dispatch", a.Key, "", "", 403, nil)
	test("POST", "/api/dispatch/confirm", s.AccessToken, "", "{}", 403, nil)
	test("GET", "/api/dispatch", s.AccessToken, "", "", 403, func(r *http.Request) { r.Header.Set("X-MeadowVM-Remote", "1") })
	test("GET", "/api/state", s.AccessToken, "", "", 200, nil)
	test("POST", "/api/instances", s.AccessToken, "", "{}", 403, nil)
	test("POST", "/api/instances/v-123456789abc/stop-setup", s.AccessToken, a.csrf, "{}", 403, nil)
	test("POST", "/api/instances/v-123456789abc/stop-setup", s.AccessToken, a.csrf, `{"confirmInstance":"v-123456789abd"}`, 403, nil)
	test("POST", "/api/instances/v-123456789abc/stop-setup", a.Key, a.csrf, `{"confirmInstance":"v-123456789abc"}`, 403, nil)
	test("DELETE", "/api/instances/not-real", s.AccessToken, "bad", "{}", 403, nil)
	test("POST", "/api/instances", s.AccessToken, a.csrf, "{\"customPath\":\"x\"}", 400, nil)
	test("POST", "/api/instances", s.AccessToken, a.csrf, "{}{}", 400, nil)
	test("POST", "/api/instances", s.AccessToken, a.csrf, "{\"name\":\""+strings.Repeat("z", 9000)+"\"}", 400, nil)
	test("POST", "/api/instances", s.AccessToken, a.csrf, "{}", 409, nil)
	test("POST", "/api/instances/abc/delete", s.AccessToken, a.csrf, "{}", 404, nil)
	test("GET", "/api/instances/..%2F..%2Fetc/log", s.AccessToken, "", "", 404, nil)
	a.sessions[s.AccessToken] = time.Now().Add(-time.Second)
	test("GET", "/api/state", s.AccessToken, "", "", 401, nil)
}
func TestTicketSingleUse(t *testing.T) {
	a := New(nil, "127.0.0.1:12345", cloud.Token(32))
	var wg sync.WaitGroup
	var winners atomic.Int32
	ticket := a.ticket()
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if a.exchange(ticket) != "" {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatal(winners.Load())
	}
	a.tickets["expired"] = time.Now().Add(-time.Second)
	if a.exchange("expired") != "" {
		t.Fatal("expired ticket was accepted")
	}
}
