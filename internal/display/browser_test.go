package display

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An opt-in real RFB test. Private sockets, no guest network, no user disks.
// The tiny boot sector puts a '>' prompt on VGA and echoes BIOS keystrokes.
func TestBrowserDesktop(t *testing.T) {
	python := os.Getenv("MEADOWVM_VIEWER_PYTHON")
	if python == "" {
		t.Skip("see web/tests/viewer.md")
	}
	for _, mode := range []string{"none", "password"} {
		t.Run(mode, func(t *testing.T) { runBrowser(t, python, mode == "password") })
	}
}

func runBrowser(t *testing.T, python string, auth bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "mv-rfb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	disk := make([]byte, 512)
	copy(disk, []byte{
		0xb8, 0x03, 0x00, 0xcd, 0x10, // set text mode
		0xbb, 0x07, 0x00, 0xb8, 0x3e, 0x0e, 0xcd, 0x10, // display prompt
		0x31, 0xc0, 0xcd, 0x16, 0xb4, 0x0e, 0xcd, 0x10, 0xeb, 0xf6, // wait, echo, repeat
	})
	disk[510], disk[511] = 0x55, 0xaa
	if err = os.WriteFile(filepath.Join(root, "test.bin"), disk, 0600); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "v")
	trace := filepath.Join(root, "events")
	vnc := "unix:" + socket
	password := ""
	if auth {
		b := make([]byte, 4)
		if _, err = rand.Read(b); err != nil {
			t.Fatal(err)
		}
		password = hex.EncodeToString(b)
		vnc += ",password=on"
	}
	q := exec.CommandContext(ctx, "qemu-system-x86_64", "-no-user-config", "-nodefaults", "-monitor", "none", "-machine", "q35,smm=off", "-accel", "tcg", "-display", "none", "-m", "128",
		"-drive", "if=none,id=test,file=test.bin,format=raw,readonly=on", "-device", "virtio-blk-pci,drive=test,bootindex=1",
		"-device", "VGA", "-vnc", vnc, "-qmp", "stdio", "-trace", "enable=vnc_msg_client*", "-D", trace)
	q.Dir = root
	q.Stderr = os.Stderr
	in, err := q.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := q.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = q.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = q.Wait() }()
	if auth {
		encoder, decoder := json.NewEncoder(in), json.NewDecoder(out)
		for _, action := range []any{map[string]string{"execute": "qmp_capabilities"}, map[string]any{"execute": "set_password", "arguments": map[string]string{"protocol": "vnc", "password": password}}} {
			if err = encoder.Encode(action); err != nil {
				t.Fatal(err)
			}
			for {
				var reply map[string]any
				if err = decoder.Decode(&reply); err != nil {
					t.Fatal(err)
				}
				if reply["error"] != nil {
					t.Fatal("QMP password setup failed")
				}
				if _, ok := reply["return"]; ok {
					break
				}
			}
		}
	}
	go io.Copy(io.Discard, out)
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, err := os.Lstat(socket); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("QEMU VNC socket not ready")
		}
		time.Sleep(30 * time.Millisecond)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/desktop/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/local-demo" || r.URL.RawQuery != "" || r.Header.Get("Cookie") != "" {
			w.WriteHeader(403)
			return
		}
		Serve(w, r, socket)
	})
	mux.HandleFunc("/viewer.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/viewer.js") })
	mux.HandleFunc("/run.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprintf(w, "const ephemeral=%q;\n", password)
		fmt.Fprint(w, script)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; connect-src 'self' ws://"+r.Host+"; img-src 'self' data:; style-src 'self' 'unsafe-inline'; object-src 'none'")
		fmt.Fprint(w, page)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	browser := exec.CommandContext(ctx, python, "../../web/tests/viewer.py", srv.URL)
	if auth {
		browser.Env = append(os.Environ(), "MEADOWVM_EXPECT_AUTH=1")
	}
	browser.Stdout = os.Stdout
	browser.Stderr = os.Stderr
	if err = browser.Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, "vnc_msg_client_pointer_event") ||
		(!strings.Contains(log, "vnc_msg_client_ext_key_event") && !strings.Contains(log, "vnc_msg_client_key_event")) {
		t.Fatalf("QEMU did not receive input events. Trace size: %d", len(log))
	}
	for _, want := range []string{"button_mask=1", "button_mask=0", "down=1 sym=65507 ", "down=1 sym=65513 ", "down=1 sym=65535 ", "down=0 sym=65535 ", "down=0 sym=65513 ", "down=0 sym=65507 "} {
		if !strings.Contains(log, want) {
			t.Errorf("missing QEMU trace %s", want)
		}
	}
	t.Log("verified pointer click and complete Ctrl+Alt+Delete down/up sequence")
}

const page = "<!doctype html><html lang='en'><head><meta charset='utf-8'><script defer src='/viewer.js'></script><script defer src='/run.js'></script></head><body><div id='stage' style='width:620px;height:420px;display:grid;place-items:center;overflow:hidden;background:black'></div><button id='retry'>Reconnect</button><button id='leave'>Disconnect</button><button id='cad'>CAD</button><button id='full'>Full screen</button><input id='outside'><output></output></body></html>"
const script = `
const stage=document.querySelector('#stage'), output=document.querySelector('output');
let count=0, prompts=0;
let next='valid';
const viewer=attachDesktop(stage,{
 id:'demo',
 askPassword:ephemeral ? async()=>{output.dataset.prompts=String(++prompts);return next==='cancel' ? null : ephemeral} : undefined,
 request:async()=>{output.dataset.requests=String(++count);return {ticket:'local-demo'}},
 onStatus:(text,ok)=>{output.textContent=text;output.dataset.online=String(ok)}
});
document.querySelector('#retry').onclick=viewer.reconnect;
document.querySelector('#leave').onclick=viewer.disconnect;
document.querySelector('#cad').onclick=viewer.sendCAD;
document.querySelector('#full').onclick=()=>stage.requestFullscreen();
`
