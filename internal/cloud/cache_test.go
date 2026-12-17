package cloud

import (
	"context"
	"crypto/sha256"
	"fmt"
	"meadowvm/internal/images"
	"os"
	"strings"
	"testing"
	"time"
)

func TestImageCacheLifecycle(t *testing.T) {
	m := testManager(t)
	im := images.Catalog()[0]
	im.Size = 4
	im.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("good")))
	id := im.ID
	m.mu.Lock()
	m.catalog[id] = im
	m.images[id].Size = im.Size
	m.mu.Unlock()
	path := images.Path(m.imageDir(), im)
	load := func(body string, length int64) error {
		return m.ImportImage(context.Background(), id, length, strings.NewReader(body))
	}
	for _, bad := range []string{"", "abc", "fake", "extra"} {
		if load(bad, 4) == nil {
			t.Fatal("accepted invalid content")
		}
		if entries, e := os.ReadDir(m.imageDir()); e != nil || len(entries) != 0 {
			t.Fatal("partial cache published", entries, e)
		}
	}
	if load("good", 5) == nil {
		t.Fatal("invalid declared size")
	}
	if err := load("good", 4); err != nil {
		t.Fatal(err)
	}
	if load("good", 4) == nil {
		t.Fatal("replaced base")
	}
	st, e := os.Stat(path)
	if e != nil || st.Mode().Perm() != 0444 {
		t.Fatal(st, e)
	}
	m.mu.Lock()
	m.items["test"] = &Instance{Status: "stopped", Request: Request{ImageID: id}}
	m.mu.Unlock()
	if m.RemoveImage(id) == nil {
		t.Fatal("removed a backing file for a stopped instance")
	}
	m.mu.Lock()
	delete(m.items, "test")
	m.mu.Unlock()
	check := func(want string) {
		t.Helper()
		if err := m.Verify(id); err != nil {
			t.Fatal(err)
		}
		m.mu.Lock()
		f := m.flights[id]
		m.mu.Unlock()
		if f != nil {
			select {
			case <-f.done:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out")
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if s := m.images[id]; s.Status != want || (s.VerifiedAt != nil) != (want == "ready") {
			t.Fatalf("got %+v, want %s", s, want)
		}
	}
	check("ready")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("oops"), 0600); err != nil {
		t.Fatal(err)
	}
	check("error")
	if b, err := os.ReadFile(path); err != nil || string(b) != "oops" {
		t.Fatal("verification replaced a file")
	}
	if err := m.RemoveImage(id); err != nil {
		t.Fatal(err)
	}
	if m.Verify(id) == nil {
		t.Fatal("verified deleted file")
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if m.RemoveImage(id) == nil || load("good", 4) == nil {
		t.Fatal("followed a symlink")
	}
}
