package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"
)

type monitor struct {
	net.Conn
	dec *json.Decoder
}

type reply struct {
	Greeting json.RawMessage        `json:"QMP"`
	Return   json.RawMessage        `json:"return"`
	Event    string                 `json:"event"`
	Error    *struct{ Desc string } `json:"error"`
}

func (m *monitor) execute(name string, dst any) error {
	if err := json.NewEncoder(m).Encode(map[string]string{"execute": name}); err != nil {
		return err
	}
	return m.receive(name, dst)
}

func (m *monitor) receive(name string, dst any) error {
	for {
		var r reply
		if err := m.dec.Decode(&r); err != nil {
			return err
		}
		if r.Event != "" {
			continue
		}
		if r.Error != nil {
			return fmt.Errorf("QMP %s: %s", name, r.Error.Desc)
		}
		if len(r.Return) == 0 {
			return errors.New("非法 QMP 响应")
		}
		if dst != nil {
			return json.Unmarshal(r.Return, dst)
		}
		return nil
	}
}

func connect(ctx context.Context, s Spec) (*monitor, error) {
	addr, e := socket(s)
	if e != nil {
		return nil, e
	}
	if st, err := os.Lstat(addr); err != nil {
		return nil, err
	} else if st.Mode()&os.ModeSocket == 0 {
		return nil, errors.New("QMP 路径不是 Unix 套接字")
	}
	dialer := net.Dialer{Timeout: 500 * time.Millisecond}
	c, err := dialer.DialContext(ctx, "unix", addr)
	if err != nil {
		return nil, err
	}
	return handshake(ctx, c, s)
}

func handshake(ctx context.Context, c net.Conn, s Spec) (*monitor, error) {
	var err error
	until := time.Now().Add(1500 * time.Millisecond)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	if err = c.SetDeadline(until); err != nil {
		c.Close()
		return nil, err
	}
	m := &monitor{c, json.NewDecoder(io.LimitReader(c, 65536))}
	var hello reply
	if err = m.dec.Decode(&hello); err != nil {
		c.Close()
		return nil, err
	}
	if len(hello.Greeting) == 0 {
		c.Close()
		return nil, errors.New("QMP 握手失败")
	}
	if err = m.execute("qmp_capabilities", nil); err != nil {
		c.Close()
		return nil, err
	}
	var id struct{ UUID string }
	if err = m.execute("query-uuid", &id); err != nil {
		c.Close()
		return nil, err
	}
	if !strings.EqualFold(id.UUID, identity(s)) {
		c.Close()
		return nil, errors.New("QEMU 实例身份不一致，已拒绝操作")
	}
	return m, nil
}

// State returns an error on an ambiguous state. A caller that intends to
// delete or replace a disk must not proceed on an error.
func State(s Spec) (bool, error) {
	if err := validate(s); err != nil {
		return false, err
	}
	if _, err := os.Lstat(s.Dir); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	c, err := connect(context.Background(), s)
	if err == nil {
		c.Close()
		return true, nil
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return false, err
	}
	f, lockErr := lease(s)
	if lockErr != nil {
		return false, lockErr
	}
	f.Close()
	return false, nil
}

func Running(s Spec) bool {
	ok, _ := State(s)
	return ok
}

var ErrPowerPending = errors.New("已发送关机请求，45 秒内未收到关机完成信号。虚拟机仍在运行")

func Stop(ctx context.Context, s Spec, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validate(s); err != nil {
		return err
	}
	if _, err := os.Lstat(s.Dir); os.IsNotExist(err) {
		return nil
	}
	c, err := connect(ctx, s)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			f, lockErr := lease(s)
			if lockErr == nil {
				f.Close()
				return nil
			}
			return lockErr
		}
		return err
	}
	command := "system_powerdown"
	wait := 45 * time.Second
	if force {
		command = "quit"
		wait = 10 * time.Second
	}
	err = c.execute(command, nil)
	c.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return waitForExit(ctx, s, wait, force)
}
func waitForExit(ctx context.Context, s Spec, wait time.Duration, force bool) error {
	deadline, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if force {
				return errors.New("强制关机后进程仍未退出，请检查宿主机状态")
			}
			return ErrPowerPending
		case <-ticker.C:
			f, lockErr := lease(s)
			if errors.Is(lockErr, errBusy) {
				continue
			}
			if lockErr != nil {
				return lockErr
			}
			f.Close()
			return nil
		}
	}
}
