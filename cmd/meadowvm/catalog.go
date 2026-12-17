package main

import (
	"errors"
	"fmt"
	"meadowvm/internal/cloud"
	"time"
)

const imageUsage = "meadowvm image download|verify ID 或 image import ID FILE 或 image remove ID --yes"

// Only IDs returned by this host are valid. No arbitrary URI, filename or
// caller-supplied digest can be used to create a new pin.
func (c *client) imageAction(args []string, all []cloud.Image) error {
	if len(args) < 2 {
		return errors.New(imageUsage)
	}
	var im cloud.Image
	for _, v := range all {
		if v.ID == args[1] {
			im = v
			break
		}
	}
	if im.ID == "" {
		return cloud.ErrMissing
	}
	route := "/api/images/" + im.ID
	switch args[0] {
	case "import":
		if len(args) != 3 {
			return errors.New(imageUsage)
		}
		return c.file(route+"/import", args[2], false, false)
	case "remove":
		if len(args) != 3 || args[2] != "--yes" {
			return errors.New(imageUsage)
		}
		return c.request("DELETE", route, struct{}{}, nil)
	case "download", "verify":
		if len(args) != 2 {
			return errors.New(imageUsage)
		}
		if err := c.request("POST", route+"/"+args[0], struct{}{}, nil); err != nil {
			return err
		}
	default:
		return errors.New(imageUsage)
	}
	// Download and verification are asynchronous. Don't report success on 202.
	until := time.Now().Add(42 * time.Minute)
	for time.Now().Before(until) {
		var now struct{ Images []cloud.Image }
		if err := c.request("GET", "/api/state", nil, &now); err != nil {
			return err
		}
		found := false
		for _, v := range now.Images {
			if v.ID != im.ID {
				continue
			}
			found = true
			switch v.Status {
			case "ready":
				if v.VerifiedAt == nil {
					return errors.New("镜像缺少校验时间，请运行 image verify")
				}
				printJSON(v)
				return nil
			case "error":
				return fmt.Errorf("镜像准备失败，%s", v.Error)
			case "missing":
				return errors.New("镜像已不存在")
			}
		}
		if !found {
			return cloud.ErrMissing
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("等待镜像超时，请检查镜像库中的实际状态")
}
