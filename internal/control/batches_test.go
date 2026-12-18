package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"meadowvm/internal/cloud"
)

type fakeMachines struct {
	state  cloud.State
	taken  chan string
	finish chan error
}

func (f *fakeMachines) State() cloud.State { return f.state }
func (f *fakeMachines) StartBatchItem(v cloud.Instance, op string) (<-chan error, error) {
	if op != "start" && op != "stop" && op != "restart" {
		panic("unexpected destructive operation")
	}
	if v.Name == "changed" {
		return nil, cloud.ErrBatchChanged
	}
	if v.Name == "no-space" {
		return nil, errors.New("资源不足")
	}
	f.taken <- v.ID
	return f.finish, nil
}
func batchFixture(t *testing.T) (*batchService, *fakeMachines) {
	f := &fakeMachines{taken: make(chan string, 40), finish: make(chan error, 40)}
	for n := 0; n < 33; n++ {
		f.state.Instances = append(f.state.Instances, cloud.Instance{ID: fmt.Sprintf("v-%012d", n), Request: cloud.Request{Name: fmt.Sprintf("dev-%d", n)}, Status: "running"})
	}
	b := newBatches(f)
	t.Cleanup(b.close)
	return b, f
}
func TestBatchOnlyApprovedTargets(t *testing.T) {
	b, f := batchFixture(t)
	v := f.state.Instances
	v[1].Status = "stopped"
	v[2].MediaAttached = true
	v[3].ShutdownPending = true
	v[4].Name = "no-space"
	v[5].Name = "changed"
	v[6].Setup = "installing"
	v[7].Error = "preexisting"
	var ids []string
	for _, x := range v[:10] {
		ids = append(ids, x.ID)
	}
	p, e := b.preview("user", "stop", ids)
	if e != nil {
		t.Fatal(e)
	}
	if len(f.taken) > 0 || len(b.history("user", "")) > 0 {
		t.Fatal("executed or exposed unconfirmed preview")
	}
	for _, n := range []int{1, 2, 3, 6, 7} {
		if p.Items[n].Status != "skipped" || p.Items[n].Message == "" {
			t.Fatal(n, p.Items[n])
		}
	}
	if _, e = b.confirm("other", p.ID); e == nil {
		t.Fatal("cross-user confirmation")
	}
	var started atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.confirm("user", p.ID); err == nil {
				started.Add(1)
			}
		}()
	}
	wg.Wait()
	if started.Load() != 1 {
		t.Fatal("confirmation replayed")
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case id := <-f.taken:
			got[id] = true
		case <-time.After(time.Second):
			t.Fatal("worker did not start")
		}
	}
	if len(f.taken) != 0 || b.history("user", p.ID)[0].Done {
		t.Fatal("returned prematurely or exceeded concurrency limit")
	}
	f.finish <- nil
	select {
	case id := <-f.taken:
		got[id] = true
	case <-time.After(time.Second):
		t.Fatal("queue blocked")
	}
	f.finish <- nil
	f.finish <- errors.New("guest refused")
	b.wg.Wait()
	for _, n := range []int{0, 8, 9} {
		if !got[v[n].ID] {
			t.Fatal(n, got)
		}
	}
	if len(got) != 3 || len(b.history("other", "")) != 0 {
		t.Fatal("unexpected target or cross-session history")
	}
	result := b.history("user", p.ID)[0]
	counts := map[string]int{}
	for _, item := range result.Items {
		counts[item.Status]++
		if item.Message == "" {
			t.Fatal("missing result")
		}
	}
	if !result.Done || counts["succeeded"] != 2 || counts["failed"] != 2 || counts["skipped"] != 6 {
		t.Fatal(result)
	}
	if p.Items[0].Status != "eligible" {
		t.Fatal("mutable preview")
	}
}
func TestBatchStaleAndInvalid(t *testing.T) {
	b, f := batchFixture(t)
	var ids []string
	for _, v := range f.state.Instances {
		ids = append(ids, v.ID)
	}
	for _, bad := range [][]string{nil, ids, {ids[0], ids[0]}, {"unknown"}} {
		if _, err := b.preview("me", "stop", bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, action := range []string{"delete", "force-stop", "stop-setup", "nat", ""} {
		if _, e := b.preview("me", action, ids[:1]); e == nil {
			t.Fatal(action)
		}
	}
	first, _ := b.preview("me", "restart", ids[:32])
	next, _ := b.preview("me", "stop", ids[:1])
	if _, e := b.confirm("me", first.ID); e == nil {
		t.Fatal("replaced preview worked")
	}
	b.entries[next.ID].ExpiresAt = time.Now().Add(-time.Second)
	if _, e := b.confirm("me", next.ID); e == nil {
		t.Fatal("expired plan worked")
	}
	none, e := b.preview("me", "start", ids[:2])
	if e != nil || len(none.Items) != 2 {
		t.Fatal(e)
	}
	if _, e = b.confirm("me", none.ID); e == nil {
		t.Fatal("submitted skipped items")
	}
	if len(f.taken) != 0 {
		t.Fatal("unexpected execution")
	}
}
func TestBatchHTTP(t *testing.T) {
	b, f := batchFixture(t)
	a := New(nil, "127.0.0.1:17942", cloud.Token(32))
	a.batches.close()
	a.batches = b
	defer a.Close()
	owner := a.exchange(a.ticket())
	other := a.exchange(a.ticket())
	send := func(method, path, token, payload string, want int) batchView {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+a.Host+"/api/batches"+path, strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		if token != "" {
			r.Header.Set("X-MeadowVM-CSRF", a.csrf)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte(a.Key)) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		var v batchView
		if want < 300 && path != "" {
			if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
				t.Fatal(e)
			}
		}
		return v
	}
	data := `{"action":"restart","ids":["v-000000000000"]}`
	send("POST", "/preview", a.Key, data, 403)
	send("POST", "/preview", "", data, 401)
	p := send("POST", "/preview", owner, data, 200)
	d := `{"id":"` + p.ID + `"}`
	send("POST", "/confirm", other, d, 409)
	send("POST", "/confirm", owner, strings.Replace(d, "}", `,"ids":["v-000000000001"]}`, 1), 400)
	send("POST", "/confirm", owner, d, 202)
	send("POST", "/confirm", owner, d, 409)
	send("GET", "/"+p.ID, other, "", 404)
	f.finish <- nil
	b.wg.Wait()
	if !send("GET", "/"+p.ID, owner, "", 200).Done {
		t.Fatal("missing history")
	}
}
