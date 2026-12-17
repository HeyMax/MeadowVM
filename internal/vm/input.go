package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Input is intentionally narrower than QMP. Coordinates are normalized to
// the display, not pixels on a particular host or browser.
type Input struct {
	Key    string   `json:"key,omitempty"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Button string   `json:"button,omitempty"`
}

var keys = regexp.MustCompile("^(?:[a-z0-9]|f(?:[1-9]|1[0-2])|esc|tab|ret|space|backspace|delete|home|end|insert|pgup|pgdn|left|right|up|down|dot|comma|slash|backslash|minus|equal|bracket_left|bracket_right|semicolon|apostrophe|grave_accent|spc)$")

func (e Input) command() (map[string]any, error) {
	if e.Key != "" {
		if e.X != nil || e.Y != nil || e.Button != "" {
			return nil, errors.New("按键和鼠标不能同时发送")
		}
		parts := strings.Split(strings.ToLower(e.Key), "+")
		if len(parts) > 4 {
			return nil, errors.New("按键组合过长")
		}
		codes := []map[string]string{}
		seen := map[string]bool{}
		for index, k := range parts {
			if k == "enter" {
				k = "ret"
			}
			if k == "space" {
				k = "spc"
			}
			if k == "win" || k == "cmd" {
				k = "meta_l"
			}
			if seen[k] || (index < len(parts)-1 && k != "ctrl" && k != "alt" && k != "shift" && k != "meta_l") || (index == len(parts)-1 && !keys.MatchString(k) && k != "meta_l") {
				return nil, fmt.Errorf("不支持按键 %q", k)
			}
			seen[k] = true
			codes = append(codes, map[string]string{"type": "qcode", "data": k})
		}
		return map[string]any{"execute": "send-key", "arguments": map[string]any{"keys": codes, "hold-time": 55}}, nil
	}
	if e.X == nil || e.Y == nil || *e.X < 0 || *e.X > 1 || *e.Y < 0 || *e.Y > 1 || math.IsNaN(*e.X) || math.IsNaN(*e.Y) {
		return nil, errors.New("需要 0 到 1 之间的 x 和 y")
	}
	if e.Button == "" {
		e.Button = "left"
	}
	if e.Button != "left" && e.Button != "right" && e.Button != "middle" {
		return nil, errors.New("只支持 left、right 或 middle")
	}
	var events []map[string]any
	for _, axis := range []string{"x", "y"} {
		p := *e.X
		if axis == "y" {
			p = *e.Y
		}
		events = append(events, map[string]any{"type": "abs", "data": map[string]any{"axis": axis, "value": int(math.Round(p * 32767))}})
	}
	events = append(events, map[string]any{"type": "btn", "data": map[string]any{"button": e.Button, "down": true}})
	return map[string]any{"execute": "input-send-event", "arguments": map[string]any{"events": events}}, nil
}
func SendInput(ctx context.Context, s Spec, e Input) error {
	if !s.graphical() {
		return errors.New("未启用图形桌面")
	}
	cmd, err := e.command()
	if err != nil {
		return err
	}
	c, err := connect(ctx, s)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = json.NewEncoder(c).Encode(cmd); err != nil {
		return err
	}
	if err = c.receive(cmd["execute"].(string), nil); err != nil {
		return err
	}
	if e.Key != "" {
		return nil
	}
	args := cmd["arguments"].(map[string]any)
	events := args["events"].([]map[string]any)
	up := events[2]
	up["data"].(map[string]any)["down"] = false
	args["events"] = []map[string]any{up}
	if err = json.NewEncoder(c).Encode(cmd); err != nil {
		return err
	}
	return c.receive("input-send-event", nil)
}
