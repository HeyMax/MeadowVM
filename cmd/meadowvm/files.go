package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (c *client) file(path, file string, windows, screenshot bool) error {
	var input *os.File
	size := int64(0)
	if !screenshot {
		var err error
		input, err = os.Open(file)
		if err != nil {
			return err
		}
		defer input.Close()
		st, err := input.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return errors.New("请选择常规文件")
		}
		size = st.Size()
		if path == "/api/media" {
			path += "?name=" + url.QueryEscape(filepath.Base(file)) + "&windows=" + strconv.FormatBool(windows)
		}
	}
	var src io.Reader
	if input != nil {
		src = input
	} else {
		src = strings.NewReader("{}")
		size = 2
	}
	req, e := http.NewRequest("POST", "http://"+c.Host+path, src)
	if e != nil {
		return e
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("X-MeadowVM-CSRF", c.csrf)
	if screenshot {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	c.h.Timeout = 30 * time.Minute
	resp, e := c.h.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var out struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return fmt.Errorf("%s %s", resp.Status, out.Error)
	}
	if screenshot {
		if resp.Header.Get("Content-Type") != "image/png" {
			return errors.New("未返回 PNG 桌面")
		}
		out, e := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = io.Copy(out, resp.Body)
		err := out.Close()
		if e != nil {
			os.Remove(file)
			return e
		}
		if err != nil {
			return err
		}
		fmt.Println(file)
		return nil
	}
	_, e = io.Copy(os.Stdout, resp.Body)
	return e
}
