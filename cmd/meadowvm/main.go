// MeadowVM runs as the local account, never as a privileged system daemon.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"meadowvm/internal/agents"
	"meadowvm/internal/cloud"
	"meadowvm/internal/control"
	"meadowvm/internal/vm"
)

type endpoint struct{ Host, Key string }

var dir string

func main() {
	syscall.Umask(0077)
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	dir = os.Getenv("MEADOWVM_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".meadowvm")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		log.Fatal(err)
	}
	if err = run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "meadowvm:", err)
		os.Exit(1)
	}
}
func usage() {
	fmt.Println(`MeadowVM  ` + cloud.Version + `
  meadowvm up                    启动服务并打开控制台
  meadowvm open | url            打开控制台或打印一次性登录地址
  meadowvm doctor                检查主机与依赖
  meadowvm serve                 前台运行
  meadowvm down                  停止控制面，保留正在运行的云主机
  meadowvm ls | status           查看云主机或完整状态 JSON
  meadowvm create NAME [CPU MiB GiB] [--image ID] [--network nat|isolated] [--desktop|--workstation]
  meadowvm media | import FILE.iso [--windows]
  meadowvm desktop NAME | screenshot NAME FILE.png
  meadowvm windows-network NAME e1000e|virtio ISO_ID|- isolated|nat [--allow-nat]
  meadowvm key NAME ctrl+alt+delete | click NAME X Y [left|right]
  meadowvm payload NAME BUILD.zip | unmount-payload NAME | eject NAME
  meadowvm start|stop|restart|force-stop|log|ssh NAME
  meadowvm images | backups | volumes | events
  meadowvm image download|verify ID
  meadowvm image import ID FILE | image remove ID --yes
  meadowvm wait NAME [SECONDS]    等待 SSH 实际登录成功
  meadowvm backup NAME LABEL
  meadowvm recover BACKUP_ID
  meadowvm snapshot NAME LABEL
  meadowvm restore NAME SNAPSHOT_ID --yes
  meadowvm rm NAME --yes         仅删除已停止的云主机
  meadowvm ssh NAME [COMMAND ...]
  meadowvm agents [codex|deepseek|antigravity|claude]
  meadowvm agents install deepseek|antigravity
  meadowvm mcp [--client NAME | --manage] [--desktop INSTANCE_ID]
  meadowvm version`)
}
func run(args []string) error {
	if len(args) == 0 {
		args = []string{"up"}
	}
	op := args[0]
	switch op {
	case "agents":
		if len(args) == 3 && args[1] == "install" {
			if os.Geteuid() == 0 {
				return errors.New("请使用普通账户接入 Agent")
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			path, err := agents.Install(home, exe, args[2])
			if err != nil {
				return err
			}
			if path != "" {
				fmt.Println("原配置备份", path)
			}
			fmt.Println("已添加 MeadowVM。请重新加载客户端的 MCP 连接或新建会话。")
			return nil
		}
		if len(args) == 1 {
			printJSON(agents.Clients())
			return nil
		}
		for _, p := range agents.Clients() {
			if len(args) == 2 && p.ID == args[1] {
				fmt.Println(p.Snippet)
				return nil
			}
		}
		return errors.New("meadowvm agents [codex|deepseek|antigravity|claude]")
	case "mcp":
		return serveMCP(args[1:], os.Stdin, os.Stdout)
	case "help", "--help", "-h":
		usage()
		return nil
	case "version", "--version":
		fmt.Println(cloud.Version)
		return nil
	case "doctor":
		base := dir
		if _, err := os.Stat(base); err != nil {
			base = filepath.Dir(base)
		}
		h := cloud.Inspect(base)
		printJSON(h)
		if h.Problem != "" {
			return errors.New(h.Problem)
		}
		return nil
	case "serve":
		return serve()
	case "up":
		return up()
	}
	cl, err := connect()
	if err != nil {
		return fmt.Errorf("未连接到本机控制面，请运行 meadowvm up（%w）", err)
	}
	switch op {
	case "node":
		return node(cl, args[1:])
	case "open", "url":
		return cl.open(op == "url")
	case "down":
		return cl.request("POST", "/internal/down", nil, nil)
	}
	var state cloud.State
	if err = cl.request("GET", "/api/state", nil, &state); err != nil {
		return err
	}
	cl.csrf = state.CSRF
	state.CSRF = ""
	switch op {
	case "status":
		printJSON(state)
		return nil
	case "media":
		printJSON(state.Media)
		return nil
	case "import":
		if len(args) < 2 || len(args) > 3 || len(args) == 3 && args[2] != "--windows" {
			return errors.New("meadowvm import FILE.iso [--windows]")
		}
		return cl.file("/api/media", args[1], len(args) == 3, false)
	case "image":
		return cl.imageAction(args[1:], state.Images)
	case "images":
		printJSON(state.Images)
		return nil
	case "volumes":
		printJSON(state.Volumes)
		return nil
	case "backups":
		printJSON(state.Backups)
		return nil
	case "events":
		var events json.RawMessage
		if e := cl.request("GET", "/api/events", nil, &events); e != nil {
			return e
		}
		printJSON(events)
		return nil
	case "recover":
		if len(args) != 2 {
			return errors.New("meadowvm recover BACKUP_ID")
		}
		for _, b := range state.Backups {
			if b.ID == args[1] {
				return cl.request("POST", "/api/backups/"+b.ID+"/restore", nil, nil)
			}
		}
		return cloud.ErrMissing
	case "ls":
		for _, v := range state.Instances {
			fmt.Printf("%-15s %-25s %-12s SSH:%d ready=%v %s\n", v.ID, v.Name, v.Status, v.SSHPort, v.Ready, v.Error)
		}
		return nil
	}
	if len(args) < 2 {
		return errors.New("请指定云主机名称，运行 meadowvm help 查看用法")
	}
	if op == "create" {
		if len(state.Images) < 1 {
			return errors.New("没有适配镜像")
		}
		r := cloud.Request{Name: args[1], CPUs: 1, MemoryMiB: 1024, DiskGiB: 8, ImageID: state.Images[0].ID}
		pos := []string{args[0], args[1]}
		for i := 2; i < len(args); i++ {
			switch args[i] {
			case "--workstation":
				r.Workstation = true
				r.Desktop = true
				r.MemoryMiB = 1536
				r.CPUs = 2
			case "--desktop":
				r.Desktop = true
			case "--network":
				i++
				if i >= len(args) || r.InitialNetwork != "" || (args[i] != "isolated" && args[i] != "nat") {
					return errors.New("请指定一次 --network nat 或 --network isolated")
				}
				r.InitialNetwork = args[i]
			case "--image":
				i++
				if i >= len(args) {
					return errors.New("缺少镜像 ID")
				}
				r.ImageID = args[i]
			default:
				pos = append(pos, args[i])
			}
		}
		args = pos
		for _, im := range state.Images {
			if im.ID == r.ImageID {
				r.MemoryMiB = max(r.MemoryMiB, im.MinMemoryMiB)
				r.DiskGiB = max(r.DiskGiB, im.MinDiskGiB)
			}
		}
		for _, im := range state.Media {
			if im.ID == r.ImageID {
				r.Desktop = true
				r.CPUs = 2
				r.MemoryMiB = 2048
				r.DiskGiB = 32
				if im.Windows {
					r.CPUs = 4
					r.MemoryMiB = 8192
					r.DiskGiB = 80
				}
			}
		}
		if len(args) == 5 {
			r.CPUs, _ = strconv.Atoi(args[2])
			r.MemoryMiB, _ = strconv.Atoi(args[3])
			r.DiskGiB, _ = strconv.Atoi(args[4])
		} else if len(args) != 2 {
			return errors.New("meadowvm create NAME [CPU MiB GiB] [--image ID] [--network nat|isolated] [--desktop|--workstation]")
		}
		var v cloud.Instance
		if e := cl.request("POST", "/api/instances", r, &v); e != nil {
			return e
		}
		printJSON(v)
		return nil
	}
	var vm cloud.Instance
	for _, v := range state.Instances {
		if v.Name == args[1] || v.ID == args[1] {
			vm = v
			break
		}
	}
	if vm.ID == "" {
		return cloud.ErrMissing
	}
	path := "/api/instances/" + vm.ID
	switch op {
	case "windows-network":
		if !vm.Windows || vm.Status != "stopped" || len(args) < 5 || len(args) > 6 {
			return errors.New("请对已关机的 Windows 执行 windows-network NAME e1000e|virtio ISO_ID|- isolated|nat [--allow-nat]")
		}
		nic, iso, network := args[2], args[3], args[4]
		if nic != "virtio" && nic != "e1000e" {
			return errors.New("请选择 virtio 或 e1000e")
		}
		if iso == "-" {
			iso = ""
		}
		if network == "nat" && (len(args) != 6 || args[5] != "--allow-nat") {
			return errors.New("NAT 允许访问外网、宿主机和局域网，请明确传入 --allow-nat")
		}
		if network != "nat" && (network != "isolated" || len(args) != 5) {
			return errors.New("无效网络或多余参数")
		}
		return cl.request("PATCH", path, cloud.Config{CPUs: vm.CPUs, MemoryMiB: vm.MemoryMiB, Ports: vm.Ports, Network: network, WindowsNIC: &nic, DriverImageID: &iso}, nil)
	case "key", "click":
		input, err := parseInput(op, args[2:])
		if err != nil {
			return err
		}
		return cl.request("POST", path+"/input", input, nil)
	case "eject":
		return cl.request("POST", path+"/eject", nil, nil)
	case "desktop":
		if !vm.Desktop || vm.Status != "running" {
			return errors.New("请先启动带桌面的虚拟机")
		}
		return cl.openTo(false, vm.ID)
	case "screenshot", "payload":
		if len(args) != 3 {
			return errors.New("需要文件路径")
		}
		return cl.file(path+"/"+op, args[2], false, op == "screenshot")
	case "unmount-payload":
		return cl.request("DELETE", path+"/payload", nil, nil)
	case "wait":
		seconds := 180
		if len(args) > 2 {
			seconds, _ = strconv.Atoi(args[2])
			if seconds < 1 || seconds > 3600 {
				return errors.New("超时范围 1–3600 秒")
			}
		}
		end := time.Now().Add(time.Duration(seconds) * time.Second)
		for time.Now().Before(end) {
			var current cloud.State
			if err := cl.request("GET", "/api/state", nil, &current); err != nil {
				return err
			}
			found := false
			for _, guest := range current.Instances {
				if guest.ID != vm.ID {
					continue
				}
				found = true
				if guest.Setup == "error" {
					return errors.New(guest.SetupMessage)
				}
				if guest.Status == "running" && guest.Ready && (!guest.Workstation || guest.Setup == "ready" || os.Getenv("MEADOWVM_SETUP_BOOTSTRAP") == "1") {
					if guest.ISO {
						fmt.Println(guest.Name, "console ready (guest installation not verified)")
					} else {
						fmt.Println(guest.Name, "SSH ready")
					}
					return nil
				}
				if guest.Status == "error" || guest.Status == "stopped" {
					return fmt.Errorf("%s %s %s", guest.Name, guest.Status, guest.Error)
				}
			}
			if !found {
				return cloud.ErrMissing
			}
			time.Sleep(time.Second)
		}
		return errors.New("等待 SSH 超时，请检查串口日志")
	case "backup":
		if len(args) != 3 {
			return errors.New("meadowvm backup NAME LABEL")
		}
		return cl.request("POST", path+"/backups", map[string]string{"name": args[2]}, nil)
	case "log":
		var resp struct{ Log string }
		if e := cl.request("GET", path+"/log", nil, &resp); e != nil {
			return e
		}
		fmt.Print(strings.Map(func(r rune) rune {
			if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r < 160) {
				return -1
			}
			return r
		}, resp.Log))
		return nil
	case "ssh":
		if vm.Status != "running" {
			return errors.New("云主机没有运行")
		}
		user := ""
		for _, im := range state.Images {
			if im.ID == vm.ImageID {
				user = im.User
			}
		}
		if user == "" {
			return cloud.ErrMissing
		}
		a := cloud.SSHArgs(dir, vm, user, false)
		command := exec.Command("ssh", append(a, args[2:]...)...)
		command.Stdin = os.Stdin
		command.Stdout = os.Stdout
		command.Stderr = os.Stderr
		return command.Run()
	case "start", "stop", "restart", "force-stop":
		return cl.request("POST", path+"/"+op, nil, nil)
	case "snapshot":
		if len(args) != 3 {
			return errors.New("请指定快照名称")
		}
		return cl.request("POST", path+"/snapshots", map[string]string{"name": args[2]}, nil)
	case "restore":
		if len(args) != 4 || args[3] != "--yes" {
			return errors.New("还原会覆盖当前系统盘内容，请指定快照 ID 和 --yes")
		}
		for _, s := range vm.Snapshots {
			if s.ID == args[2] {
				return cl.request("POST", path+"/snapshots/"+s.ID+"/restore", nil, nil)
			}
		}
		return cloud.ErrMissing
	case "rm":
		if len(args) != 3 || args[2] != "--yes" {
			return errors.New("删除不可恢复，请用 --yes 确认")
		}
		return cl.request("DELETE", path, nil, nil)
	}
	return errors.New("未知命令，请运行 meadowvm help")
}
func printJSON(v any) { e := json.NewEncoder(os.Stdout); e.SetIndent("", "  "); _ = e.Encode(v) }
func socket() string  { return filepath.Join(dir, "control.sock") }
func marker() string  { return filepath.Join(dir, "endpoint.json") }

type client struct {
	endpoint
	h    *http.Client
	csrf string
}

func connect() (*client, error) {
	data, err := os.ReadFile(marker())
	if err != nil {
		return nil, err
	}
	cl := new(client)
	if err = json.Unmarshal(data, &cl.endpoint); err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(cl.Host)
	if err != nil || host != "127.0.0.1" || len(cl.Key) != 64 {
		return nil, errors.New("控制端点无效")
	}
	cl.h = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket())
	}}}
	return cl, nil
}
func (c *client) request(method, path string, input, out any) error {
	b, e := json.Marshal(input)
	if e != nil {
		return e
	}
	req, e := http.NewRequest(method, "http://"+c.Host+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("X-MeadowVM-CSRF", c.csrf)
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.h.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var x struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&x)
		return fmt.Errorf("%s %s", resp.Status, x.Error)
	}
	if out == nil {
		_, e = io.Copy(io.Discard, resp.Body)
		return e
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
func (c *client) open(printOnly bool) error { return c.openTo(printOnly, "") }
func (c *client) openTo(printOnly bool, desktop string) error {
	var r struct{ Token string }
	if err := c.request("POST", "/api/ticket", nil, &r); err != nil {
		return err
	}
	link := "http://" + c.Host + "/#token=" + r.Token
	if desktop != "" {
		link += "&desktop=" + desktop
	}
	if !printOnly && os.Getenv("MEADOWVM_NO_BROWSER") != "1" {
		if runtime.GOOS == "darwin" {
			if exec.Command("/usr/bin/open", link).Run() == nil {
				return nil
			}
		} else if os.Getenv("DISPLAY")+os.Getenv("WAYLAND_DISPLAY") != "" {
			if exec.Command("xdg-open", link).Run() == nil {
				return nil
			}
		}
	}
	fmt.Println(link)
	return nil
}
func up() error {
	if c, e := connect(); e == nil && c.open(false) == nil {
		return nil
	}
	if err := cloud.Prepare(dir); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logs, err := os.OpenFile(filepath.Join(dir, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer logs.Close()
	cmd := exec.Command(exe, "serve")
	cmd.Stdout = logs
	cmd.Stderr = logs
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for i := 0; i < 100; i++ {
		select {
		case <-exited:
			return fmt.Errorf("启动失败，请查看 %s", logs.Name())
		case <-time.After(100 * time.Millisecond):
			if c, e := connect(); e == nil && c.open(false) == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("启动未确认，请查看 %s", logs.Name())
}
func serve() error {
	if os.Geteuid() == 0 {
		return errors.New("请使用普通用户启动MeadowVM")
	}
	m, err := cloud.Open(dir)
	if err != nil {
		return err
	}
	defer m.Close()
	port := os.Getenv("MEADOWVM_PORT")
	if port == "" {
		port = "17942"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return errors.New("端口号无效")
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return err
	}
	defer l.Close()
	if st, e := os.Lstat(socket()); e == nil && st.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(socket())
	}
	local, err := net.Listen("unix", socket())
	if err != nil {
		return err
	}
	defer local.Close()
	ep := endpoint{l.Addr().String(), cloud.Token(32)}
	api := control.New(m, ep.Host, ep.Key)
	if e := api.EnableFleet(dir); e != nil {
		log.Print("宿主机登记文件不可用，已禁用远端管理。请检查 hosts.json 和 node.id。")
	}
	defer api.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	admin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "local-cli"
		if r.Method == "POST" && r.URL.Path == "/internal/down" && r.Header.Get("Authorization") == "Bearer "+ep.Key {
			w.WriteHeader(204)
			cancel()
			return
		}
		api.ServeHTTP(w, r)
	})
	settings := func(h http.Handler) *http.Server {
		return &http.Server{Handler: h, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
	}
	browser, cli := settings(api), settings(admin)
	b, _ := json.Marshal(ep)
	if err = cloud.Atomic(marker(), b); err != nil {
		return err
	}
	defer os.Remove(marker())
	fmt.Printf("MeadowVM %s · http://%s · run meadowvm open to sign in\n", cloud.Version, ep.Host)
	end := make(chan error, 2)
	go func() { end <- browser.Serve(l) }()
	go func() { end <- cli.Serve(local) }()
	select {
	case err = <-end:
	case <-ctx.Done():
		err = nil
	}
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	// A stalled upload must not leave a worker blocked on a request body
	// after the shutdown grace period. This closes HTTP sockets only.
	if browser.Shutdown(shutdown) != nil {
		_ = browser.Close()
	}
	if cli.Shutdown(shutdown) != nil {
		_ = cli.Close()
	}
	return err
}

func parseInput(op string, args []string) (vm.Input, error) {
	if op == "key" && len(args) == 1 {
		return vm.Input{Key: args[0]}, nil
	}
	if op == "click" && (len(args) == 2 || len(args) == 3) {
		x, e := strconv.ParseFloat(args[0], 64)
		if e != nil {
			return vm.Input{}, e
		}
		y, e := strconv.ParseFloat(args[1], 64)
		if e != nil {
			return vm.Input{}, e
		}
		button := "left"
		if len(args) == 3 {
			button = args[2]
		}
		return vm.Input{X: &x, Y: &y, Button: button}, nil
	}
	return vm.Input{}, errors.New("meadowvm key NAME ctrl+alt+delete 或 meadowvm click NAME 0.5 0.5")
}
