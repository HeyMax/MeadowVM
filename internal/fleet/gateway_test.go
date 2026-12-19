package fleet

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFleetGatewayBoundaries(t *testing.T) {
	g := &gateway{addr: "127.0.0.1:17942", tickets: map[[32]byte]time.Time{}, sessions: map[[32]byte]time.Time{}}
	ticket, session := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if !g.remember(g.tickets, ticket, time.Minute) || !g.allows(g.tickets, ticket, true) || g.allows(g.tickets, ticket, true) {
		t.Fatal("ticket replay")
	}
	g.remember(g.tickets, ticket, -time.Second)
	if g.allows(g.tickets, ticket, true) {
		t.Fatal("expired ticket")
	}
	res := &http.Response{StatusCode: 200, Request: httptest.NewRequest("POST", "/api/session", nil), Header: http.Header{"Set-Cookie": {"private"}}, Body: io.NopCloser(strings.NewReader(`{"accessToken":"` + session + `"}`))}
	if e := g.filter(res); e != nil || res.Header.Get("Set-Cookie") != "" {
		t.Fatal("bad session", e)
	}
	origin := "http://" + g.addr
	for _, tc := range []struct {
		method, path, bearer, origin string
		code                         int
	}{
		{"GET", "/api/hosts", session, origin, 200},
		{"GET", "/api/hosts", session, "https://outside.example", 403},
		{"GET", "/api/state", ticket, origin, 401},
		{"POST", "/api/session", "", origin, 401},
		{"POST", "/api/hosts", session, origin, 403},
		{"POST", "/api/hosts/other/open", session, origin, 403},
		{"GET", "/api/dispatch", session, origin, 403},
		{"POST", "/api/dispatch/confirm", session, origin, 403},
		{"POST", "/api/macos/open", session, origin, 403},
		{"POST", "/api/ticket", session, origin, 403},
		{"GET", "/api/desktop/foo", session, "", 403},
		{"GET", "/fleet.js", "", origin, 200},
		{"GET", "/hosts.json", "", origin, 404},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Host = g.addr
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Authorization", "Bearer "+tc.bearer)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("%s %s got %d", tc.method, tc.path, w.Code)
		}
	}
}
