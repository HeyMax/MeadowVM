package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SSH is deliberately non-interactive. Neither a password, executable name,
// private key path nor SSH option can be supplied by a browser request.
type SSH struct{}

func sshArgs(t Target) ([]string, error) {
	if !t.valid() {
		return nil, ErrIdentity
	}
	args := []string{"-F", "/dev/null", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no", "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "PermitLocalCommand=no", "-o", "ConnectionAttempts=1", "-o", "ConnectTimeout=7", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-o", "LogLevel=ERROR", "-p", strconv.Itoa(t.Port), "-l", t.User}
	if p := os.Getenv("MEADOWVM_KNOWN_HOSTS"); p != "" {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "%$\n\r\t \"'") {
			return nil, errors.New("请检查服务的 known_hosts 路径")
		}
		st, e := os.Lstat(p)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
			return nil, errors.New("known_hosts 不是受保护的普通文件")
		}
		args = append(args, "-o", "UserKnownHostsFile="+p)
	}
	if p := os.Getenv("MEADOWVM_SSH_IDENTITY"); p != "" {
		st, e := os.Lstat(p)
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "%$\r\n") || e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, errors.New("SSH 身份文件必须是当前用户独占的普通文件")
		}
		args = append(args, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-i", p)
	}
	return args, nil
}
func sshCommand(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	for _, k := range []string{"HOME", "USER", "LOGNAME", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Dir = "/"
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

type capped struct{ buf bytes.Buffer }

func (b *capped) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 1<<20 {
		return 0, errors.New("远端响应过大")
	}
	return b.buf.Write(p)
}
func (SSH) Inspect(ctx context.Context, t Target, open bool) (NodeReply, error) {
	args, e := sshArgs(t)
	if e != nil {
		return NodeReply{}, e
	}
	mode := "info"
	if open {
		mode = "open"
	}
	// Exactly two possible, constant remote commands. Never interpolate labels,
	// paths, addresses or instance IDs into the remote shell.
	cmd := sshCommand(ctx, append(args, "--", t.Address, `"$HOME/.local/bin/meadowvm" node `+mode))
	var out, stderr capped
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if e = cmd.Run(); e != nil {
		msg := strings.ToLower(stderr.buf.String())
		switch {
		case strings.Contains(msg, "host key verification failed"), strings.Contains(msg, "remote host identification has changed"):
			return NodeReply{}, errors.New("未验证 SSH 主机密钥。请先在终端核对服务器指纹，确认无误后再登记")
		case strings.Contains(msg, "permission denied"):
			return NodeReply{}, errors.New("SSH 密钥登录失败，请检查用户名和可用密钥")
		case strings.Contains(msg, "no such file"), strings.Contains(msg, "not found"), strings.Contains(msg, "meadowvm:"):
			return NodeReply{}, errors.New("请确认对端已在 ~/.local/bin 安装新版 MeadowVM 并运行 meadowvm up")
		default:
			return NodeReply{}, errors.New("无法连接远端 MeadowVM，请检查 SSH 地址、端口和服务状态")
		}
	}
	var reply NodeReply
	if json.Unmarshal(out.buf.Bytes(), &reply) != nil {
		return NodeReply{}, ErrIdentity
	}
	return reply, nil
}

// Each HTTP connection has its own SSH direct-tcpip channel. The only
// destination is the remote control plane's loopback endpoint.
func (SSH) Dial(ctx context.Context, t Target, port int) (net.Conn, error) {
	args, err := sshArgs(t)
	if err != nil || port < 1024 || port > 65535 {
		return nil, ErrIdentity
	}
	args = append(args, "-W", "127.0.0.1:"+strconv.Itoa(port), "--", t.Address)
	life, cancel := context.WithCancel(ctx)
	cmd := sshCommand(life, args)
	stdin, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		return nil, e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		_ = stdin.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, e
	}
	app, bridge := net.Pipe()
	stop := context.AfterFunc(life, func() { _ = bridge.Close() })
	go func() { _, _ = io.Copy(stdin, bridge); _ = stdin.Close(); cancel() }()
	go func() {
		_, _ = io.Copy(bridge, stdout)
		_ = bridge.Close()
		_ = cmd.Wait()
		stop()
		cancel()
	}()
	return app, nil
}
