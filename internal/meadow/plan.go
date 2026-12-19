package meadow

import (
	"errors"
	"fmt"
	"meadowvm/internal/cloud"
	"regexp"
	"strings"
	"time"
)

var validName = regexp.MustCompile("^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$")

// A following hardware quantity is not part of the requested OS version.
var osVersion = regexp.MustCompile(`(?:ubuntu|乌班图|乌邦图|debian|戴比安|fedora|alpine|rocky|alma\s?linux|opensuse|suse)(?:\s+(?:linux|leap|lts))?\s*v?([0-9]+(?:\.[0-9]+)*)(.*)$`)
var quantity = regexp.MustCompile(`^\s*(?:个?核|台|[gmt](?:i?b)?\b|v?cpu|cores?)`)

func requestedVersion(q string) string {
	m := osVersion.FindStringSubmatch(q)
	if len(m) == 0 || quantity.MatchString(m[2]) {
		return ""
	}
	return m[1]
}

var validLabel = regexp.MustCompile("^[\\pL\\pN._ -]{1,40}$")

func byID(s cloud.State, id string) (cloud.Instance, bool) {
	for _, v := range s.Instances {
		if v.ID == id {
			return v, true
		}
	}
	return cloud.Instance{}, false
}
func link(v cloud.Instance, tab string) Link {
	title := map[string]string{"": "查看详情", "desktop": "打开桌面", "ssh": "查看 SSH 连接", "snapshots": "查看快照", "log": "查看串口日志"}[tab]
	u := "#vm/" + v.ID
	if tab != "" {
		u += "/" + tab
	}
	return Link{title, u}
}
func links(v cloud.Instance) []Link {
	out := []Link{link(v, "")}
	if v.Status == "running" {
		if v.Desktop {
			out = append(out, link(v, "desktop"))
		}
		if !v.ISO && v.Ready {
			out = append(out, link(v, "ssh"))
		}
	}
	return out
}
func status(v cloud.Instance) string {
	if v.Status == "running" {
		switch {
		case v.Setup == "error":
			return "桌面准备失败"
		case v.Workstation && v.Setup != "ready":
			return "桌面准备中"
		case v.Workstation:
			return "桌面就绪"
		case v.ISO:
			return "运行中，系统安装状态未知"
		case v.Ready:
			return "运行中，SSH 可用"
		default:
			return "运行中，等待 SSH"
		}
	}
	label := map[string]string{"stopped": "已关机", "error": "异常", "creating": "创建中", "stopping": "正在关机", "starting": "启动中", "snapshotting": "快照处理中", "backing-up": "备份中", "restoring": "还原中", "uploading": "传包中"}
	if t := label[v.Status]; t != "" {
		return t
	}
	return "状态待确认"
}
func nextName(s cloud.State, prefix string) string {
	used := make(map[string]bool)
	for _, v := range s.Instances {
		used[v.Name] = true
	}
	for n := 1; ; n++ {
		x := fmt.Sprintf("%s-%d", prefix, n)
		if !used[x] {
			return x
		}
	}
}
func capacity(s cloud.State) (int, int) {
	cpu := s.Host.CPUs * 2
	ram := s.Host.MemoryMiB * 3 / 4
	for _, v := range s.Instances {
		if v.Status != "stopped" {
			cpu -= v.CPUs
			ram -= v.MemoryMiB
		}
	}
	return max(0, cpu), max(0, ram)
}
func canCreate(s cloud.State, r cloud.Request) error {
	if !validName.MatchString(r.Name) {
		return errors.New("名称请用小写字母开头，可带数字或短横线，最长 40 位。")
	}
	if s.Host.Problem != "" {
		return errors.New(s.Host.Problem)
	}
	for _, v := range s.Instances {
		if v.Name == r.Name {
			return fmt.Errorf("已有 %s，请换一个名称。", r.Name)
		}
	}
	if r.CPUs < 1 || r.CPUs > 8 || r.MemoryMiB < 512 || r.MemoryMiB > 16384 || r.DiskGiB < 2 || r.DiskGiB > 256 {
		return errors.New("每台支持 1–8 核、512 MiB–16 GiB 内存、2–256 GiB 系统盘。请调整规格。")
	}
	if s.Host.FreeDiskGiB < 2 {
		return errors.New("可用磁盘不足 2 GiB，请先释放空间。")
	}
	cpu, ram := capacity(s)
	if r.MemoryMiB > ram || r.CPUs > cpu {
		return fmt.Errorf("已为宿主保留资源。现在还可分配 %d 核和 %s 内存，请减小规格。", cpu, mem(ram))
	}
	return nil
}
func windows(s cloud.State) string {
	if s.Host.WindowsProblem != "" {
		return "Windows 依赖未就绪。" + s.Host.WindowsProblem
	}
	if s.Host.SecureBootPreparing {
		return "正在准备安全启动固件，完成后再创建。"
	}
	if s.Host.SecureBootProblem != "" {
		return "当前无法确认安全启动。" + s.Host.SecureBootProblem
	}
	for _, m := range s.Media {
		if m.Windows && m.Arch == s.Host.Arch {
			return ""
		}
	}
	return "需要你在镜像库导入与宿主架构匹配的正版 Windows 11 安装 ISO，并标记为 Windows。"
}
func inventory(s cloud.State) Reply {
	if len(s.Instances) == 0 {
		return reply("answer", "目前没有虚拟机。可以先建一台轻量桌面，或选一台只用命令行的服务器。", "给我一台 Linux 桌面", "创建一台 Debian 服务器", "查看镜像库")
	}
	lines := []string{fmt.Sprintf("共有 %d 台虚拟机。", len(s.Instances))}
	for n, v := range s.Instances {
		if n >= 10 {
			lines = append(lines, "其余实例可在云主机列表查看。")
			break
		}
		lines = append(lines, v.Name+" · "+status(v)+" · "+describe(v.Request))
	}
	return answer(strings.Join(lines, "\n"), Link{"查看全部", "#home"})
}
func diag(s cloud.State, v cloud.Instance, q string) Reply {
	if v.Windows && !v.SecureBoot {
		return answer("这台 Windows 用的是旧固件，无法保证支持安全启动。保留原虚拟机和 TPM 状态。请在镜像库准备安全启动固件，再新建一台 Windows 进行安装。我不会原地重置密钥。", Link{"检查镜像与固件", "#images"}, link(v, "desktop"))
	}
	if v.Error != "" || v.Setup == "error" {
		return answer(v.Name+" 当前"+status(v)+"。"+v.Error+" "+v.SetupMessage, link(v, ""), link(v, "log"))
	}
	if has(q, "windows", "win11", "安全启动", "tpm", "secure boot") || v.Windows {
		if reason := windows(s); reason != "" {
			return answer(reason, Link{"查看镜像与固件", "#images"})
		}
		return answer("安装盘及安全固件已配置。完整硬件兼容性仍要由 Windows 安装程序验证。安装和许可需你确认。", Link{"镜像与安装盘", "#images"})
	}
	if v.ID != "" {
		return answer(v.Name+" · "+status(v)+"。"+v.SetupMessage, append(links(v), link(v, "log"))...)
	}
	if s.Host.Problem != "" {
		return answer(s.Host.Problem, Link{"检查宿主机", "#host"})
	}
	return inventory(s)
}
func planFor(s cloud.State, raw string, i Intent, focus string, prior *Intent, detached bool) (Reply, *proposal, string, *Intent) {
	q := normalize(raw)
	selected, ok := byID(s, focus)
	explicit := recognizedTarget(q, s)
	if len(explicit) == 1 {
		selected = explicit[0]
		ok = true
	}
	if i.Target != "" && len(explicit) == 0 {
		ok = false
		for _, v := range s.Instances {
			if v.ID == i.Target || v.Name == i.Target {
				selected = v
				ok = true
				break
			}
		}
	}
	if len(explicit) == 0 && (i.System == "windows" || strings.Contains(q, "windows")) && (!ok || !selected.Windows) {
		count := 0
		for _, v := range s.Instances {
			if v.Windows {
				selected = v
				count++
			}
		}
		ok = count == 1
	}
	respond := func(r Reply) (Reply, *proposal, string, *Intent) { return r, nil, "", nil }
	clarify := func(text string, suggestions ...string) (Reply, *proposal, string, *Intent) {
		return reply("clarify", text, suggestions...), nil, "", &i
	}
	if i.Action == "fleet" {
		target := Link{"打开宿主机", "#host"}
		if has(q, "迁移", "migrate", "migration") {
			return respond(answer("请在本机控制台的「宿主机」里选择「冷迁移」。目前只支持已正常关机、没有快照和附加盘的同架构 Linux 云主机。系统盘和 SSH 私钥会传给你确认的目标。源机保留，请勿同时启动两台。暂不支持热迁移。", target))
		}
		if has(q, "同步镜像", "镜像同步", "sync image") {
			return respond(answer("在镜像库准备好 Linux 云镜像，再到本机「宿主机 → 同步镜像」选择已登记的同架构目标。两端都会核对摘要，已有相同缓存时会跳过传输。", target, Link{"打开镜像库", "#images"}))
		}
		return respond(answer("请在本机「宿主机」里登记已核对 SSH 指纹的工作站，然后点该页的「创建云主机」。填写规格后会比较本机和远端的容量、加速方式与镜像缓存。选好位置再确认。当前没有创建或连接任何主机。", target))
	}
	if i.Action == "access" {
		if i.System == "macos" {
			return respond(answer("macOS 实验环境的网络单独设置。新建默认允许联网（NAT），安装时也可选择隔离。Meadow 不会读取或同步宿主机代理。", Link{"查看原生面板入口", "#images"}))
		}
		info := "仅从宿主机访问开发服务，可以保持隔离并添加端口映射。需要主动联网时，先关机，在概览的「编辑规格与网络」里选择允许联网（NAT）。这也会允许访问宿主机和局域网，不会自动同步宿主代理。"
		if ok && len(explicit) <= 1 {
			current := "当前配置为隔离，不能主动上网。"
			if selected.Network == "nat" {
				current = "当前配置允许联网（NAT）。这只表示配置，尚未检测连通性。"
			}
			for _, p := range selected.Ports {
				current += fmt.Sprintf("\n宿主机 127.0.0.1:%d → 客机 TCP %d。", p.Host, p.Guest)
			}
			return answer(selected.Name+" · "+current+"\n"+info, link(selected, "")), nil, selected.ID, nil
		}
		return respond(answer(info, Link{"选择主机", "#home"}))
	}
	if i.System == "macos" {
		if has(q, "windows", "win11", "win 11", "win10") {
			return respond(answer("Windows 电脑可以通过 MeadowVM Connect 连接一台你有权使用的 Mac。原生 macOS 虚拟机需要在受支持的 Apple 芯片 Mac 上运行。", Link{"查看系统支持", "#images"}))
		}
		return respond(answer("macOS 需要受支持的 Apple Silicon Mac 和 Apple 官方恢复镜像。通过原生窗口安装，Meadow 不会代你同意许可协议。", Link{"查看 macOS 入口", "#images"}))
	}
	switch i.Action {
	case "list":
		if len(explicit) == 1 || ok && has(q, "这台", "它", "当前主机") {
			return answer(selected.Name+" · "+status(selected)+"\n"+describe(selected.Request), links(selected)...), nil, selected.ID, nil
		}
		return respond(inventory(s))
	case "capacity":
		cpu, ram := capacity(s)
		return respond(answer(fmt.Sprintf("本机 %d 个逻辑核、%s 内存，剩余磁盘 %d GiB。按当前配额还可分配 %d vCPU 和 %s 内存。按默认规格最多还能分配 %d 台轻桌面的 CPU 和内存，实际数量还受磁盘与负载影响。", s.Host.CPUs, mem(s.Host.MemoryMiB), s.Host.FreeDiskGiB, cpu, mem(ram), min(cpu/2, ram/1536)), Link{"查看宿主机", "#host"}))
	case "diagnose":
		if !ok {
			selected = cloud.Instance{}
		}
		return respond(diag(s, selected, q))
	case "backups":
		return respond(answer(fmt.Sprintf("本机共有 %d 份备份。", len(s.Backups)), Link{"查看备份", "#backups"}))
	case "images":
		names := []string{}
		for _, im := range s.Images {
			if !im.Deprecated {
				names = append(names, im.Name)
			}
		}
		return respond(answer(fmt.Sprintf("本机 %s 支持目录中的 %s，已导入 %d 张安装盘。镜像库标明了实机验证与预览的区别。", s.Host.Arch, strings.Join(names, "、"), len(s.Media)), Link{"管理镜像", "#images"}))
	case "game":
		reason := windows(s)
		if reason == "" {
			reason = "已具备 Windows 安装入口。需要你完成正版系统安装和驱动配置。"
		}
		return respond(answer(reason+"\n可以给已关机的图形虚拟机挂载游戏 ZIP，开机后从 MEADOW 光盘解压 BUILD.ZIP。虚拟显卡不保证支持 DirectX 12、反作弊或真实帧率测试。", Link{"查看镜像与安装盘", "#images"}, Link{"选择测试机", "#home"}))
	case "cancel":
		return respond(answer("已取消当前草案。正在运行的主机不受影响。"))
	case "batch":
		if has(q, "启动", "开机", "关机", "重启", "restart", "stop", "start", "reboot") {
			return respond(answer("在云主机列表点「批量操作」，选中要处理的主机，再预览启动、正常关机或重启。每批最多 32 台。安装中的主机会跳过。", Link{"打开云主机列表", "#home"}))
		}
		return respond(reply("clarify", "请先指定一台机器。对话中每次只操作一个目标，避免误改其他环境。", "列出我的环境"))
	case "unsupported":
		return respond(answer("这类操作不通过对话执行。删除、覆盖、强制关机、网络开放和文件选择都需要在对应页面手动处理。", Link{"管理虚拟机", "#home"}))
	case "edit":
		return respond(reply("clarify", "目前没有待修改的方案。你可以说出要调整的主机名和规格。", "看看我有哪些环境"))
	case "help", "unknown":
		if i.System == "windows" {
			return respond(diag(s, selected, "windows"))
		}
		return respond(reply("clarify", "可以直接说想要的环境，或告诉我操作哪台主机。我能查看资源、创建、开关机、改规格、做快照和备份。", "给我一台写代码的 Linux 桌面", "开一台 Ubuntu 服务器", "看看我有哪些环境", "检查 Windows 安全启动"))
	}
	p := &proposal{intent: i}
	p.preview.ID = cloud.Token(16)
	p.preview.ExpiresAt = time.Now().UTC().Add(3 * time.Minute)
	p.preview.ConfirmLabel = "确认执行"
	propose := func(text, headline string, details ...string) (Reply, *proposal, string, *Intent) {
		p.preview.Title = headline
		p.preview.Details = details
		return Reply{Kind: "plan", Text: text, Plan: &p.preview}, p, p.before.ID, nil
	}
	if i.Action == "create" {
		if i.System == "" {
			return clarify("想要什么环境？", "Linux 桌面", "Debian 服务器", "Windows 11")
		}
		if i.System == "other" {
			return respond(answer("该发行版还没有经过校验的内置模板。可用与本机架构相同的官方 ISO 手动安装。", Link{"导入安装盘", "#images"}))
		}
		if has(q, "桌面", "图形界面") && i.System != "workstation" && i.System != "windows" && !has(q, "不带桌面", "不要桌面", "无桌面") {
			return clarify("该发行版目前提供命令行云镜像。需要桌面时，可改用 Alpine 轻桌面，或自行导入桌面 ISO。", "给我一台 Linux 桌面", "查看镜像库")
		}
		network, err := cloud.CreationNetwork(i.network)
		if err != nil {
			return clarify(err.Error())
		}
		r := cloud.Request{CPUs: 1, MemoryMiB: 1024, DiskGiB: 8, InitialNetwork: network}
		var title string
		pc := "dev"
		extra := "SSH 登录入口仅限宿主机。"
		if i.System == "windows" {
			if why := windows(s); why != "" {
				return respond(answer(why, Link{"检查镜像与固件", "#images"}))
			}
			for _, im := range s.Media {
				if im.Windows && im.Arch == s.Host.Arch {
					if r.ImageID != "" {
						return respond(answer("有多张 Windows 安装盘，请在镜像库选定具体版本后安装。", Link{"选择安装盘", "#images"}))
					}
					r.ImageID = im.ID
					title = im.Name
				}
			}
			pc = "windows"
			r.CPUs = 4
			r.MemoryMiB = 8192
			r.DiskGiB = 80
			r.Desktop = true
			extra = "仅引导正版安装盘。安全启动、TPM 2.0。许可和安装由你完成，不保证 3D 加速。"
			for _, d := range s.Media {
				if s.Host.Arch == "arm64" && d.ID == cloud.NetKVMID && !d.Windows {
					r.UseNetKVM = true
					extra += " 将使用 VirtIO 网卡并挂载只读 NetKVM 驱动盘，需在 Windows 内安装。"
				}
			}
			if s.Host.WindowsAccelerator == "tcg" {
				extra += " 兼容模式使用软件模拟，可能等待两分钟以上。"
			}
		} else {
			family := i.System
			if family == "workstation" {
				family = "alpine"
				r.Workstation = true
				r.Desktop = true
				r.CPUs = 2
				r.MemoryMiB = 1536
				pc = "studio"
				extra = "通过浏览器使用桌面。首次由本机从 Alpine 下载桌面软件。"
			}
			version := requestedVersion(q)
			if version == "" && family == "ubuntu" && prior != nil && has(q, "改为", "改成", "换成") {
				for _, v := range []string{"20.04", "22.04", "24.04", "26.04"} {
					if strings.Contains(q, v) {
						version = v
					}
				}
			}
			if version == "" && prior != nil && prior.System == i.System && prior.image != "" {
				version = prior.image
			}
			for _, im := range s.Images {
				release := strings.Split(strings.TrimPrefix(im.ID, family+"-"), "-")[0]
				if im.Family == family && !im.Deprecated && (version == "" || im.ID == version || release == version || strings.HasPrefix(release, version+".")) {
					r.ImageID = im.ID
					title = im.Name
					r.MemoryMiB = max(r.MemoryMiB, im.MinMemoryMiB)
					r.DiskGiB = max(r.DiskGiB, im.MinDiskGiB)
					if network == "isolated" && strings.HasPrefix(im.ID, "ubuntu-26.04-") {
						extra += " Ubuntu 26.04 首次启动会等待网络就绪，隔离模式下可能需要两到四分钟。"
					}
					if im.Support == "preview" {
						extra += " 预览模板，当前架构尚未完成登录验收。"
					}
					if im.Status != "ready" {
						extra += " 首次创建会下载并校验官方镜像。"
					}
					break
				}
			}
			if r.ImageID == "" {
				return respond(answer("本机镜像目录没有与需求匹配的版本，不会自动换系统。", Link{"查看镜像库", "#images"}))
			}
			p.intent.image = r.ImageID
		}
		r.Name = i.Name
		if r.Name == "" {
			r.Name = nextName(s, pc)
		}
		if i.CPUs != 0 {
			r.CPUs = i.CPUs
		}
		if i.Memory != 0 {
			r.MemoryMiB = i.Memory
		}
		if i.Disk != 0 {
			r.DiskGiB = i.Disk
		}
		if err := canCreate(s, r); err != nil {
			return clarify(err.Error())
		}
		for _, im := range s.Images {
			if r.ImageID == im.ID && (r.MemoryMiB < im.MinMemoryMiB || r.DiskGiB < im.MinDiskGiB) {
				return clarify(fmt.Sprintf("该镜像至少要 %d MiB 内存和 %d GiB 系统盘。", im.MinMemoryMiB, im.MinDiskGiB))
			}
		}
		if r.Workstation && (r.MemoryMiB < 1024 || r.DiskGiB < 6) {
			return clarify("轻桌面至少需要 1 GiB 内存和 6 GiB 系统盘。")
		}
		if i.System == "windows" && (r.CPUs < 2 || r.MemoryMiB < 4096 || r.DiskGiB < 64) {
			return clarify("Windows 11 至少需要 2 核、4 GiB 内存和 64 GiB 系统盘。")
		}
		p.request = r
		p.intent.Name = r.Name
		if network == "nat" {
			extra = "允许联网（NAT），可访问外网、宿主机和局域网，不继承代理。" + extra
		} else {
			extra = "仅本机访问（隔离），禁止主动上网。" + extra
		}
		p.preview.ConfirmLabel = "创建并启动"
		if r.Workstation {
			title += " · 轻桌面"
		}
		return propose("我会按这份配置准备环境。你也可以继续说“改成 4G 内存”。", "新建 "+r.Name, title, describe(r), extra)
	}
	if i.Action == "volume" {
		if i.Disk == 0 {
			return clarify("需要多大的独立云盘？", "创建 20G 云盘", "创建 50G 云盘")
		}
		if i.Disk < 1 || i.Disk > 512 {
			return clarify("独立云盘容量为 1–512 GiB。")
		}
		if i.Label == "" {
			i.Label = "data-" + cloud.Token(2)
		}
		if !validLabel.MatchString(i.Label) {
			return clarify("请换个不含特殊符号的名称。")
		}
		p.intent = i
		return propose("会新建一块空盘，不会格式化或自动挂载。", "创建云盘 "+i.Label, fmt.Sprintf("容量 %d GiB，按写入量占用空间。", i.Disk))
	}
	// Never silently substitute the current selection if an explicit name is unknown.
	if len(explicit) == 0 {
		for _, w := range word.FindAllString(q, -1) {
			if w == i.Label || strings.EqualFold(w, i.Label) {
				continue
			}
			if (strings.Contains(w, "-") || strings.HasPrefix(w, "vm") || ((i.Action == "stop" || i.Action == "restart" || i.Action == "start") && !has(" stop start reboot shutdown restart please my it this the machine computer server close power off on guest instance open ", " "+w+" "))) && w != "ssh-key" && w != "vm" && w != "vms" && w != "win-11" && w != "windows" {

				return respond(reply("clarify", "找不到「"+w+"」，请核对目标。", "列出环境"))
			}
		}
	}
	if !detached && !ok && len(explicit) == 0 && len(s.Instances) == 1 && i.Target == "" && i.System != "windows" && len(word.FindAllString(q, -1)) == 0 {
		selected = s.Instances[0]
		ok = true
	}
	if !ok || len(explicit) > 1 {
		if len(s.Instances) == 0 {
			return respond(reply("clarify", "还没有可操作的虚拟机。", "给我一台 Linux 桌面", "创建一台 Debian 服务器"))
		}
		choices := []string{}
		for k, v := range s.Instances {
			if k >= 6 {
				break
			}
			choices = append(choices, v.Name)
		}
		return clarify("要操作哪一台？", choices...)
	}
	v := selected
	p.before = v
	p.intent.Target = v.ID
	if i.Action == "desktop" && !v.Desktop {
		return respond(answer(v.Name+" 没有图形设备。可使用 SSH，或新建带桌面的环境。", link(v, "ssh")))
	}
	if i.Action == "ssh" && v.ISO {
		return respond(answer("自行安装的系统需在客机里配置 SSH，先打开桌面。", link(v, "desktop")))
	}
	if i.Action == "snapshots" {
		return answer(fmt.Sprintf("%s 有 %d 个系统盘快照。", v.Name, len(v.Snapshots)), link(v, "snapshots")), nil, v.ID, nil
	}
	if i.Action == "logs" {
		return answer("日志仅在本机显示，不发送给模型。", link(v, "log")), nil, v.ID, nil
	}
	if i.Action == "ssh" || i.Action == "desktop" {
		if v.Status == "running" {
			return answer(v.Name+" · "+status(v), link(v, i.Action)), nil, v.ID, nil
		}
		p.intent.Action = "start"
	}
	if v.Status != "running" && v.Status != "stopped" {
		return respond(answer(v.Name+" 当前"+status(v)+"，暂时不能执行。", link(v, ""), link(v, "log")))
	}
	if v.Setup == "installing" {
		return respond(answer("桌面还在安装。请等待安装完成。", link(v, "desktop")))
	}
	switch p.intent.Action {
	case "start":
		if v.Status == "running" {
			return answer("已经在运行。", links(v)...), nil, v.ID, nil
		}
		return propose("启动后可以在这里继续操作。", "启动 "+v.Name, describe(v.Request))
	case "stop", "restart":
		if v.Status != "running" {
			return respond(answer("这台机器已经关机。", link(v, "")))
		}
		title := "正常关机"
		if i.Action == "restart" {
			title = "正常重启"
		}
		return propose("请先保存工作。", ""+title+" · "+v.Name, "SSH 和桌面连接会中断。若客机不响应，不自动强制断电。")
	case "resize", "snapshot", "backup":
		var label, detail string
		if i.Action == "resize" {
			if i.Disk != 0 {
				return respond(answer("暂不支持改系统盘容量。可在「云盘」扩容未挂载的数据盘。", Link{"云盘", "#volumes"}))
			}
			if i.CPUs == 0 && i.Memory == 0 {
				return clarify("请说明新规格，例如「调到 2 核 4G 内存」。")
			}
			r := v.Request
			if i.CPUs != 0 {
				r.CPUs = i.CPUs
			}
			if i.Memory != 0 {
				r.MemoryMiB = i.Memory
			}
			if r.CPUs == v.CPUs && r.MemoryMiB == v.MemoryMiB {
				return respond(answer("这台主机已经是该配置。", link(v, "")))
			}
			if r.CPUs < 1 || r.CPUs > 8 || r.MemoryMiB < 512 || r.MemoryMiB > 16384 || v.Windows && (r.CPUs < 2 || r.MemoryMiB < 4096) || v.Workstation && r.MemoryMiB < 1024 {
				return clarify("规格不符合该实例的最低要求或超过单机上限，请调整。")
			}
			cpu, ram := capacity(s)
			if v.Status == "running" && (r.CPUs > cpu+v.CPUs || r.MemoryMiB > ram+v.MemoryMiB) {
				return clarify("现有可分配资源不够，保持原配置。")
			}
			p.request = r
			label = "调整规格"
			detail = describe(v.Request) + " → " + describe(r)
		} else {
			if v.Windows || i.Action == "backup" && (v.ISO || v.PayloadBytes > 0) {
				return respond(answer("此配置不支持该操作。Windows 系统盘、TPM 与固件要一起保护，ISO 及挂载测试包的实例暂不支持备份。", link(v, "")))
			}
			label = "创建快照"
			detail = "快照只包括当前系统盘。"
			if i.Action == "backup" {
				label = "创建备份"
				detail = "独立副本包括当前系统盘和 SSH 身份，不含快照和数据云盘。"
			}
			if i.Label == "" {
				i.Label = "save-" + time.Now().Format("20060102-150405")
			}
			if !validLabel.MatchString(i.Label) {
				return clarify("请换个快照或备份名称。")
			}
			if i.Action == "snapshot" {
				for _, x := range v.Snapshots {
					if x.Name == i.Label {
						return clarify("已有同名快照。")
					}
				}
			} else {
				for _, x := range s.Backups {
					if x.Name == i.Label {
						return clarify("已有同名备份。")
					}
				}
			}
			p.intent.Label = i.Label
			detail = i.Label + " · " + detail
		}
		steps := []string{detail}
		if v.Status == "running" {
			p.steps = []string{"stop", i.Action, "start"}
			steps = append(steps, "先正常关机，再"+label+"，完成后重新启动。连接会中断，请先保存工作。")
		} else {
			p.steps = []string{i.Action}
			steps = append(steps, "不改变当前关机状态。")
		}
		return propose("请核对目标和执行顺序。", label+" · "+v.Name, steps...)
	}
	return respond(answer("暂时无法处理这项操作。", Link{"查看可用功能", "#home"}))
}
