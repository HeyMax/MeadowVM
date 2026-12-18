package meadow

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"meadowvm/internal/cloud"
)

func recheck(s cloud.State, p *proposal) error {
	switch p.intent.Action {
	case "create":
		if err := canCreate(s, p.request); err != nil {
			return err
		}
		if p.intent.System == "windows" {
			if p.request.UseNetKVM {
				found := false
				for _, d := range s.Media {
					if d.ID == cloud.NetKVMID && !d.Windows {
						found = true
					}
				}
				if !found {
					return errors.New("网卡驱动盘已更改，请重新确认")
				}
			}
			if why := windows(s); why != "" {
				return errors.New(why)
			}
			for _, iso := range s.Media {
				if iso.ID == p.request.ImageID && iso.Windows {
					return nil
				}
			}
		} else {
			for _, img := range s.Images {
				if img.ID == p.request.ImageID && !img.Deprecated {
					return nil
				}
			}
		}
		return errors.New("原镜像已变更，请重新选择")
	case "volume":
		return nil
	}
	b := p.before
	v, ok := byID(s, b.ID)
	if !ok || v.Status != b.Status || !v.CreatedAt.Equal(b.CreatedAt) || v.Request != b.Request || v.Network != b.Network || !reflect.DeepEqual(v.Ports, b.Ports) || v.Setup != b.Setup || v.PayloadBytes != b.PayloadBytes || v.WindowsNIC != b.WindowsNIC || v.DriverImageID != b.DriverImageID || v.MediaAttached != b.MediaAttached || !reflect.DeepEqual(v.Snapshots, b.Snapshots) {
		return errors.New("目标状态或配置已变化，请重新确认新的方案")
	}
	return nil
}
func (a *Assistant) update(j *job, r Reply) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r.Job = j.reply.Job
	r.Conversation = j.reply.Conversation
	j.reply = r
}
func (a *Assistant) run(t *thread, p *proposal, j *job) {
	ctx, cancel := context.WithTimeout(a.ctx, 66*time.Minute)
	defer cancel()
	progress := func(s string) { a.update(j, reply("running", s)) }
	finish := func(s string, targets ...Link) { a.update(j, Reply{Kind: "done", Text: s, Links: targets}) }
	failed := func(err error, v cloud.Instance) {
		r := fail(err.Error())
		if v.ID != "" {
			r.Links = []Link{link(v, ""), link(v, "log")}
		}
		a.update(j, r)
	}
	if e := recheck(a.backend.State(), p); e != nil {
		failed(e, p.before)
		return
	}
	i := p.intent
	v := p.before
	if i.Action == "volume" {
		disk, e := a.backend.Volume("create", "", i.Label, "", i.Disk)
		if e != nil {
			failed(e, v)
			return
		}
		for _, x := range a.backend.State().Volumes {
			if x.ID == disk.ID && x.SizeGiB == i.Disk {
				finish(fmt.Sprintf("已创建 %s，容量 %d GiB，当前未挂载。", disk.Name, disk.SizeGiB), Link{"管理云盘", "#volumes"})
				return
			}
		}
		failed(errors.New("云盘尚未回读，请检查云盘列表。"), v)
		return
	}
	steps := p.steps
	if len(steps) == 0 {
		steps = []string{i.Action}
	}
	resume := len(steps) > 1
	var finished string
	for n, op := range steps {
		if ctx.Err() != nil {
			return
		}
		if v.ID != "" && n > 0 {
			current, ok := byID(a.backend.State(), v.ID)
			if !ok || current.Status != "stopped" || !current.CreatedAt.Equal(v.CreatedAt) || current.Request != v.Request || current.Network != v.Network || !reflect.DeepEqual(current.Ports, v.Ports) || current.PayloadBytes != v.PayloadBytes {
				failed(errors.New("执行期间目标状态已变化，后续步骤已停止。"), v)
				return
			}
			v = current
		}
		var err error
		text := map[string]string{"stop": "正在等待正常关机", "start": "正在启动", "create": "正在创建", "restart": "正在重启", "resize": "正在调整规格", "snapshot": "正在保存系统盘快照", "backup": "正在导出独立备份"}[op]
		if resume {
			text = fmt.Sprintf("第 %d/%d 步 · %s", n+1, len(steps), text)
		}
		progress(text)
		switch op {
		case "create":
			v, err = a.backend.Create(p.request)
			if err == nil {
				a.mu.Lock()
				if t.pending == nil {
					t.focus = v.ID
				}
				a.mu.Unlock()
			}
		case "start", "stop", "restart":
			err = a.backend.Action(v.ID, op)
		case "resize":
			err = a.backend.Configure(v.ID, cloud.Config{CPUs: p.request.CPUs, MemoryMiB: p.request.MemoryMiB, Network: v.Network, Ports: v.Ports})
		case "snapshot":
			err = a.backend.Snapshot(v.ID, "create", i.Label)
		case "backup":
			err = a.backend.Backup(v.ID, i.Label)
		default:
			err = errors.New("此操作不在允许列表")
		}
		if err == nil {
			v, err = a.wait(ctx, v, op, p, text, progress)
		}
		if err != nil {
			if resume && op != "stop" {
				if op == "start" {
					err = fmt.Errorf("%s。自动启动没有完成：%w", finished, err)
				} else {
					err = fmt.Errorf("主机已停机，操作未完成：%w。请检查后手动启动。", err)
				}
			}
			failed(err, v)
			return
		}
		switch op {
		case "stop":
			finished = v.Name + " 已正常关机"
		case "create", "restart", "start":
			line := v.Name + " 已启动，SSH 密钥登录已验证。"
			if v.ISO {
				line = v.Name + " 的安装环境已启动。请打开桌面完成系统安装和许可确认。"
			} else if v.Workstation {
				line = v.Name + " 的轻桌面已准备好。"
			}
			if op == "restart" {
				line = "已完成重启。" + line
			}
			if resume {
				line = finished + "，已恢复运行。"
			}
			finish(line, links(v)...)
			return
		case "snapshot":
			finished = "已保存快照「" + i.Label + "」"
		case "backup":
			finished = "已完成备份「" + i.Label + "」"
		case "resize":
			finished = v.Name + " 当前规格为 " + describe(v.Request)
		}
	}
	targets := links(v)
	if i.Action == "snapshot" {
		targets = append(targets, link(v, "snapshots"))
	}
	if i.Action == "backup" {
		targets = append(targets, Link{"查看备份", "#backups"})
	}
	finish(finished+"。", targets...)
}
func (a *Assistant) wait(ctx context.Context, last cloud.Instance, op string, p *proposal, msg string, notify func(string)) (cloud.Instance, error) {
	start := time.Now()
	var boot time.Time
	var lastProgress string
	for {
		s := a.backend.State()
		v, ok := byID(s, last.ID)
		if !ok || !v.CreatedAt.Equal(last.CreatedAt) {
			return last, errors.New("任务对象已不存在或被替换。")
		}
		if v.Error != "" {
			return v, errors.New(v.Error)
		}
		if v.Status == "error" {
			return v, errors.New("操作失败，请检查实例详情。")
		}
		progress := msg + " · " + v.Name
		switch op {
		case "create", "start", "restart":
			if v.Status == "stopped" {
				return v, errors.New("虚拟机启动后已退出。")
			}
			if v.Status == "running" {
				if v.ISO {
					return v, nil
				}
				if boot.IsZero() {
					boot = time.Now()
				}
				if v.Ready {
					if !v.Workstation || v.Setup == "ready" {
						return v, nil
					}
					if v.Setup == "error" {
						return v, errors.New(v.SetupMessage)
					}
					progress = v.SetupMessage
				} else {
					progress = v.Name + " 已启动，等待 SSH 登录验证。"
					if time.Since(boot) > 5*time.Minute {
						return v, errors.New("虚拟机已启动，但 SSH 尚未就绪。请检查控制台。")
					}
				}
			} else if v.Status == "creating" || v.Status == "starting" {
				for _, im := range s.Images {
					if im.ID == v.ImageID && im.Status == "downloading" && im.Size > 0 {
						progress = fmt.Sprintf("正在准备 %s · %d%%", im.Name, im.Downloaded*100/im.Size)
					}
				}
			}
		case "stop":
			if v.Status == "stopped" {
				return v, nil
			}
		case "resize":
			if v.CPUs == p.request.CPUs && v.MemoryMiB == p.request.MemoryMiB {
				return v, nil
			}
			return v, errors.New("配置未生效。")
		case "snapshot":
			if v.Status == "stopped" {
				for _, snap := range v.Snapshots {
					if snap.Name == p.intent.Label {
						return v, nil
					}
				}
				return v, errors.New("未找到创建的快照。")
			}
		case "backup":
			if v.Status == "stopped" {
				for _, b := range s.Backups {
					if b.InstanceID == v.ID && b.Name == p.intent.Label && b.Status == "ready" {
						return v, nil
					}
				}
				return v, errors.New("备份尚未验证。")
			}
		}
		if progress != lastProgress {
			notify(progress)
			lastProgress = progress
		}
		if (op == "stop" && time.Since(start) > 65*time.Second) || (op == "snapshot" && time.Since(start) > 5*time.Minute) {
			return v, errors.New("等待超时，请查看当前状态。")
		}
		select {
		case <-ctx.Done():
			return v, errors.New("等待中断，已受理的后台任务可能仍会继续。")
		case <-time.After(450 * time.Millisecond):
		}
	}
}
