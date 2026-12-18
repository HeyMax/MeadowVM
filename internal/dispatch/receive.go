package dispatch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/fleet"
	"meadowvm/internal/images"
)

// One bounded header precedes a fixed-format payload. Never accept a path,
// archive member name, command line or URL from a browser or peer.
type header struct {
	Task   Task   `json:"task"`
	Arch   string `json:"arch"`
	SHA256 string `json:"sha256"`
	Reuse  bool   `json:"reuse"`
}

func waitForStart(ctx context.Context, m *cloud.Manager, q cloud.Request) (fleet.Receipt, error) {
	if err := m.ValidatePlacement(q); err != nil {
		return fleet.Receipt{}, err
	}
	if q.InitialNetwork != "nat" && q.InitialNetwork != "isolated" {
		return fleet.Receipt{}, invalid
	}
	v, err := m.Create(q)
	if err != nil {
		return fleet.Receipt{}, err
	}
	ack := fleet.Receipt{Result: "start-failed", InstanceID: v.ID}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ack, ctx.Err()
		case <-tick.C:
		}
		found := false
		for _, x := range m.State().Instances {
			if x.ID != v.ID {
				continue
			}
			found = true
			switch x.Status {
			case "running":
				ack.Result = "created"
				return ack, nil
			case "creating", "starting":
			default:
				return ack, errors.New("已登记，但启动失败，请在目标宿主机查看详情")
			}
		}
		if !found {
			return ack, errors.New("目标主机上的实例已移除")
		}
	}
}
func Receive(ctx context.Context, m *cloud.Manager, src io.Reader) (fleet.Receipt, error) {
	bad := fleet.Receipt{Result: "rejected"}
	in := bufio.NewReaderSize(src, 8192)
	line, err := in.ReadSlice('\n')
	if err != nil {
		return bad, invalid
	}
	var h header
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(&h) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return bad, invalid
	}
	t := h.Task
	state := local(m.State())
	if h.Arch != state.Arch || len(h.SHA256) != 64 {
		return bad, invalid
	}
	// All images must correspond to a pin in this receiving binary.
	if t.Kind == "migrate" {
		if t.Request != nil || t.InstanceID == "" || t.ImageID != "" || h.Reuse {
			return bad, invalid
		}
		v, err := m.ImportExpectedGuest(ctx, in, t.InstanceID, h.SHA256)
		if err != nil {
			return bad, err
		}
		return fleet.Receipt{Result: "migrated", InstanceID: v.ID}, nil
	}
	p := Plan{task: t, Kind: t.Kind}
	if t.Kind == "create" {
		if t.Request == nil || t.ImageID != "" || t.InstanceID != "" || t.HostID != "" {
			return bad, invalid
		}
	} else if t.Kind != "image" || t.Request != nil || t.InstanceID != "" || t.ImageID == "" {
		return bad, invalid
	}
	id := p.image()
	if findImage(state, id).SHA256 != h.SHA256 {
		return bad, invalid
	}
	if t.Kind == "create" || h.Reuse {
		if _, err = in.ReadByte(); err != io.EOF {
			return bad, invalid
		}
		if t.Kind == "create" {
			return waitForStart(ctx, m, *t.Request)
		}
		if err = m.ShareImage(ctx, id, io.Discard); err != nil {
			return bad, err
		}
		return fleet.Receipt{Result: "reused"}, nil
	}
	for _, im := range images.Catalog() {
		if im.ID == id && !im.Deprecated && im.SHA256 == h.SHA256 {
			if err = m.ImportImage(ctx, id, im.Size, in); err != nil {
				return bad, err
			}
			return fleet.Receipt{Result: "synced"}, nil
		}
	}
	return bad, invalid
}
