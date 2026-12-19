package fleet

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// Sender is an optional extension. Read-only connectors need not support it.
// Commands never include user data. The fixed helper proves its node identity
// on the same SSH connection before receiving a header or sensitive bytes.
type Sender interface {
	Deliver(context.Context, Target, string, func(context.Context, io.Writer) error) (Receipt, error)
}
type Receipt struct {
	Result     string `json:"result"`
	InstanceID string `json:"instanceId,omitempty"`
}

const DeliveryProtocol = 1

func (r *Registry) Deliver(ctx context.Context, id string, write func(context.Context, io.Writer) error) (Receipt, error) {
	r.mu.Lock()
	h, ok := r.hosts[id]
	sender, canSend := r.transport.(Sender)
	if !ok || r.closed || !canSend {
		r.mu.Unlock()
		return Receipt{}, ErrUnknown
	}
	if r.transfers[id] != nil {
		r.mu.Unlock()
		return Receipt{}, errors.New("目标宿主机有任务正在执行")
	}
	ctx, cancel := context.WithCancel(ctx)
	r.transfers[id] = cancel
	r.mu.Unlock()
	defer func() { cancel(); r.mu.Lock(); delete(r.transfers, id); r.mu.Unlock() }()
	return sender.Deliver(ctx, h.Target, h.NodeID, write)
}

func (SSH) Deliver(ctx context.Context, t Target, expected string, write func(context.Context, io.Writer) error) (Receipt, error) {
	args, err := sshArgs(t)
	if err != nil {
		return Receipt{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := sshCommand(ctx, append(args, "--", t.Address, `"$HOME/.local/bin/meadowvm" node receive`))
	input, err := cmd.StdinPipe()
	if err != nil {
		return Receipt{}, err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return Receipt{}, err
	}
	defer output.Close()
	if err = cmd.Start(); err != nil {
		return Receipt{}, errors.New("无法启动 SSH 连接")
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	rd := bufio.NewReader(io.LimitReader(output, 1025))
	handshake := time.AfterFunc(15*time.Second, cancel)
	line, err := rd.ReadString('\n')
	if !handshake.Stop() || err != nil || line != "meadowvm/1 "+expected+"\n" {
		return Receipt{}, ErrIdentity
	}
	if err = write(ctx, input); err != nil {
		return Receipt{}, err
	}
	if err = input.Close(); err != nil {
		return Receipt{}, errors.New("发送未完成，请检查远端状态")
	}
	var ack Receipt
	line, err = rd.ReadString('\n')
	if err != nil || json.Unmarshal([]byte(line), &ack) != nil || (ack.InstanceID != "" && !validVM.MatchString(ack.InstanceID)) {
		return Receipt{}, errors.New("没有收到有效回执，请刷新目标清单，确认结果后再试")
	}
	return ack, nil
}
