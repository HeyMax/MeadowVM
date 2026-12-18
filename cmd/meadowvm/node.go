package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"meadowvm/internal/dispatch"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
)

// node is a fixed SSH helper, not an HTTP listener. Never print the admin
// secret, CSRF token, personal SSH commands, file paths, or guest console data.
func node(c *client, args []string) error {
	if len(args) != 1 || (args[0] != "info" && args[0] != "open" && args[0] != "receive") {
		return errors.New("meadowvm node info | open | receive")
	}
	id, err := fleet.NodeID(dir)
	if err != nil {
		return errors.New("请先启动新版 MeadowVM 服务")
	}
	var s cloud.State
	if err = c.request("GET", "/api/state", nil, &s); err != nil {
		return err
	}
	if args[0] == "receive" {
		c.csrf = s.CSRF
		return receive(c, id)
	}
	out := fleet.NodeReply{NodeID: id, Protocol: fleet.Protocol, Inventory: dispatch.Inventory(s)}
	if args[0] == "open" {
		_, p, e := net.SplitHostPort(c.Host)
		if e != nil {
			return e
		}
		out.Port, e = strconv.Atoi(p)
		if e != nil {
			return e
		}
		var ticket struct{ Token string }
		if e = c.request("POST", "/api/ticket", nil, &ticket); e != nil {
			return e
		}
		out.Ticket = ticket.Token
	}
	printJSON(out)
	return nil
}

// receive is only invoked as a fixed SSH command. Stream to the private
// control socket with bounded replies. Do not print guest data or CLI errors.
func receive(c *client, nodeID string) error {
	if _, err := fmt.Fprintln(os.Stdout, "meadowvm/1 "+nodeID); err != nil {
		return err
	}
	req, err := http.NewRequest("POST", "http://"+c.Host+"/internal/receive", os.Stdin)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("X-MeadowVM-CSRF", c.csrf)
	c.h.Timeout = 2 * time.Hour
	res, err := c.h.Do(req)
	if err != nil {
		return errors.New("接收连接中断")
	}
	defer res.Body.Close()
	var reply fleet.Receipt
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&reply) != nil {
		return errors.New("未收到有效的操作结果")
	}
	return json.NewEncoder(os.Stdout).Encode(reply)
}
