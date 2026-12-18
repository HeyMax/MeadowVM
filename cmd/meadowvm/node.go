package main

import (
	"errors"
	"net"
	"strconv"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
)

// node is a fixed SSH helper, not an HTTP listener. Never print the admin
// secret, CSRF token, personal SSH commands, file paths, or guest console data.
func node(c *client, args []string) error {
	if len(args) != 1 || (args[0] != "info" && args[0] != "open") {
		return errors.New("meadowvm node info | open")
	}
	id, err := fleet.NodeID(dir)
	if err != nil {
		return errors.New("请先启动新版 MeadowVM 服务")
	}
	var s cloud.State
	if err = c.request("GET", "/api/state", nil, &s); err != nil {
		return err
	}
	h := s.Host
	out := fleet.NodeReply{NodeID: id, Protocol: fleet.Protocol, Inventory: fleet.Inventory{
		Version: h.Version, Arch: h.Arch, OS: h.OS, Accelerator: h.Accelerator, CPUs: h.CPUs, MemoryMiB: h.MemoryMiB, FreeDiskGiB: h.FreeDiskGiB, Instances: []fleet.Guest{},
	}}
	for _, v := range s.Instances {
		out.Inventory.Instances = append(out.Inventory.Instances, fleet.Guest{ID: v.ID, Name: v.Name, Status: v.Status, CPUs: v.CPUs, MemoryMiB: v.MemoryMiB, DiskGiB: v.DiskGiB, Network: v.Network, Desktop: v.Desktop})
	}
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
