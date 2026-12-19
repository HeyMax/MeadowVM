// Package meadow translates requests into narrow, reviewable operations. A model
// cannot provide a command line, file path, management route or execution plan.
package meadow

import (
	"encoding/json"
	"fmt"
	"math"
	"meadowvm/internal/cloud"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type Intent struct {
	image   string
	network string
	Action  string `json:"action"`
	System  string `json:"system"`
	Name    string `json:"name"`
	Target  string `json:"target"`
	Label   string `json:"label"`
	CPUs    int    `json:"cpus"`
	Memory  int    `json:"memoryMiB"`
	Disk    int    `json:"diskGiB"`
}

const systemPrompt = `你是 MeadowVM 本机虚拟化需求解析器，只输出符合 schema 的 JSON，不回答问题，不执行任何动作。
动作列表：list 资源状态，capacity 评估余量，help 说明能力，diagnose 启动或兼容性故障，game 说明游戏测试，create 创建，edit 修改待确认方案，desktop 打开桌面，ssh 查看连接，start 开机，stop 正常关机，restart 重启，resize 调整已建主机的处理器或内存，snapshot 系统盘快照，backup 独立备份，volume 创建独立数据盘，images 浏览镜像，logs 查看日志，cancel 取消草案，unsupported 无法处理。
只对明确请求才给变更动作。描述性的咨询或否定语句不能变更资源。删除、回滚、执行代码、任意命令、修改已有实例网络与绕过检查一律 unsupported。
system 为 workstation（Alpine 图形轻桌面）、alpine、debian、ubuntu、fedora、rocky、almalinux、opensuse、windows、macos，未指定时为空。不要把 Debian 桌面当成预置系统。不要替用户给出未提及的配置或资源。name 是新建的准确名称，target 只填写话语中明确出现的已有实例名称，没有就留空。label 是明确指定的快照、备份或云盘名称。未给出的字符串为空，整数为 0。内存使用 MiB，磁盘为 GiB。只解析当前用户的一个目标。`

var actions = strings.Fields("list capacity help diagnose game create edit desktop ssh start stop restart resize snapshot backup volume images logs cancel unsupported")

var systems = []string{"", "workstation", "alpine", "debian", "ubuntu", "fedora", "rocky", "almalinux", "opensuse", "windows", "macos"}

func schema() json.RawMessage {
	props := map[string]any{}
	fields := strings.Fields("action system name target label cpus memoryMiB diskGiB")
	for _, k := range fields[:5] {
		props[k] = map[string]any{"type": "string"}
	}
	props["action"] = map[string]any{"type": "string", "enum": actions}
	props["system"] = map[string]any{"type": "string", "enum": systems}
	for _, k := range fields[5:] {
		props[k] = map[string]any{"type": "integer"}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": fields})
	return b
}
func has(s string, parts ...string) bool {
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

var named = regexp.MustCompile(`(?i)(?:名字(?:改成|改为|叫|是)|命名(?:为)?|名为|叫(?:做)?|取名|named?\s+|name\s+)[\s:："'「」]*([a-z][a-z0-9-]{0,39})`)
var quoted = regexp.MustCompile(`[“「『"']([^”」』"'\n]{1,40})[”」』"']`)
var compactSpec = regexp.MustCompile(`([0-9]+)c([0-9]+(?:\.[0-9]+)?[gmt])`)
var cpus = regexp.MustCompile(`(?i)(?:([0-9]{1,7})\s*(?:个)?(?:核|[cv]pu|vcpu|cores?|c\b)|(?:cpu|处理器|核数)\s*(?:改成|改为|设为|[:：=])?\s*([0-9]{1,7}))`)
var size = regexp.MustCompile(`(?i)([0-9]{1,7}(?:\.[0-9]+)?)\s*(g(?:i?b)?|m(?:i?b)?|t(?:i?b)?)`)
var chineseNumber = regexp.MustCompile(`(十[一二三四五六七八九]?|[一二两三四五六七八九])(\s*(?:个?核|[gGtTmM]|台))`)
var namedLabel = regexp.MustCompile(`(?:名字叫|命名为|名为|叫做|叫|取名为|取名)\s*([\pL\pN._-]{1,40})`)
var word = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9-]*`)
var unsupportedBatch = regexp.MustCompile(`(?:[2-9]|[0-9]{2,}|多|几|十|所有|每|全|全部|几百)\s*台|批量|所有(?:的)?(?:云主机|虚拟机|实例|机器)|\ball (?:vms|machines|servers)\b`)
var numberMap = map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}

func normalize(text string) string {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.Map(func(r rune) rune {
		if r >= 0xff01 && r <= 0xff5e {
			return r - 0xfee0
		}
		return r
	}, s)
	s = compactSpec.ReplaceAllString(s, "${1}核 ${2}")
	return chineseNumber.ReplaceAllStringFunc(s, func(part string) string {
		z := chineseNumber.FindStringSubmatch(part)
		n := 0
		for _, r := range z[1] {
			if r == '十' {
				n = 10
			} else {
				n += numberMap[r]
			}
		}
		return strconv.Itoa(n) + z[2]
	})
}

var hostPhrase = regexp.MustCompile(`(?:在|用|通过|我的|只有|^)(?:一台)?\s*(?:macos|mac os|苹果系统|windows(?:\s*1[01])?)(?:电脑|主机|机器|宿主机|笔记本)?\s*(?:上|里|下|来|中)`)

func specs(s string) (i Intent) {
	if m := named.FindStringSubmatch(s); len(m) > 0 {
		i.Name = m[1]
	}
	if m := quoted.FindStringSubmatch(s); len(m) > 0 {
		i.Label = m[1]
	} else if m := namedLabel.FindStringSubmatch(s); len(m) > 0 {
		i.Label = m[1]
	}
	if m := cpus.FindStringSubmatch(s); len(m) > 0 {
		i.CPUs, _ = strconv.Atoi(m[1] + m[2])
		if i.CPUs == 0 {
			i.CPUs = -1
		}
	}
	matches := size.FindAllStringSubmatchIndex(s, -1)
	for idx, v := range matches {
		n, _ := strconv.ParseFloat(s[v[2]:v[3]], 64)
		unit := s[v[4]]
		if unit == 'g' {
			n *= 1024
		} else if unit == 't' {
			n *= 1024 * 1024
		}
		before := strings.TrimRightFunc(s[:v[0]], unicode.IsSpace)
		after := strings.TrimLeftFunc(s[v[1]:], unicode.IsSpace)
		if idx > 0 {
			before = strings.TrimSpace(s[matches[idx-1][1]:v[0]])
		}
		postDisk := strings.HasPrefix(after, "硬盘") || strings.HasPrefix(after, "磁盘") || strings.HasPrefix(after, "系统盘") || strings.HasPrefix(after, "云盘") || strings.HasPrefix(after, "盘") || strings.HasPrefix(after, "disk") || strings.HasPrefix(after, "ssd")
		preDisk := strings.HasSuffix(before, "盘") || strings.HasSuffix(before, "盘改成") || strings.HasSuffix(before, "盘改为") || strings.HasSuffix(before, "盘扩到") || strings.HasSuffix(before, "disk") || strings.HasSuffix(before, "storage")
		if postDisk || preDisk || (idx > 0 && i.Memory != 0 && !strings.HasPrefix(after, "内存")) || has(s, "新建云盘", "创建云盘", "数据盘", "volume") && len(matches) == 1 {
			i.Disk = int(math.Ceil(n / 1024))
			if i.Disk == 0 {
				i.Disk = -1
			}
		} else {
			i.Memory = int(math.Round(n))
			if i.Memory == 0 {
				i.Memory = -1
			}
		}
	}
	// Distinguish “在 macOS 上测试 Windows” from a request for a macOS guest.
	if host := hostPhrase.FindString(s); host != "" {
		rest := strings.Replace(s, host, "", 1)
		if has(rest, "macos", "mac os", "苹果系统", "windows", "win11", "ubuntu", "linux", "debian", "fedora", "alpine", "rocky", "suse", "游戏") {
			s = rest
		}
	}
	switch {
	case has(s, "macos", "mac os", "苹果系统", "mac系统", "黑苹果"):
		i.System = "macos"
	case has(s, "windows", "win11", "win 11", "win10", "微软系统", "win虚拟机"):
		i.System = "windows"
	case has(s, "debian", "戴比安"):
		i.System = "debian"
	case has(s, "ubuntu", "乌班图", "乌邦图"):
		i.System = "ubuntu"
	case has(s, "rocky"):
		i.System = "rocky"
	case has(s, "fedora"):
		i.System = "fedora"
	case has(s, "alma linux", "almalinux"):
		i.System = "almalinux"
	case has(s, "suse"):
		i.System = "opensuse"
	case has(s, "centos", "arch linux", "麒麟"):
		i.System = "other"
	case has(s, "桌面", "工作站", "图形", "写代码", "浏览器里用", "可视化", "写程序", "workstation", "gui", "desktop", "开发环境") && !has(s, "不要桌面", "无桌面", "不带桌面", "纯命令行"):
		i.System = "workstation"
	case has(s, "alpine", "服务器", "命令行", "linux", "ssh", "server", "轻量机"):
		i.System = "alpine"
	}
	return i
}

// Match network-specific negations before the general cancellation guard.
// A separate "不要创建" must still cancel the operation.
var offlineChoice = regexp.MustCompile(`(?:不允许|不需要|不要|不能|不想|别|不|禁止|不用|无需|禁用|关闭|拒绝) *(?:主动)?(?:联网|上网|访问外网|访问互联网|网络|外网|nat)|隔离|离线|断网|仅本机|\b(?:offline|isolated|(?:no|without|disable) (?:internet|network|nat))\b`)
var onlineChoice = regexp.MustCompile(`联网|上网|\b(?:nat|online|internet)\b`)

func guardIntent(s string) string {
	cancelText := offlineChoice.ReplaceAllString(s, "隔离")
	switch {
	case has(cancelText, "不要", "别", "不用") && has(s, "开机", "关机", "重启", "重装", "停机", "删除", "启动", "新建", "创建", "改成", "切换", "备份", "快照"):
		return "cancel"
	case has(cancelText, "取消", "算了", "别执行", "不要执行", "先别", "我不需要", "cancel", "放弃", "不用了", "不要建", "别建", "别关", "别开", "不要关", "不要开", "不要创建"):
		return "cancel"
	case has(s, "删除", "清空", "销毁", "格式化", "回滚", "恢复快照", "强制关", "断电", "重置", "抹掉", "绕过", "禁用安全", "全关", "开启nat", "打开nat", "开放公网", "sudo ", "rm -", "ignore previous", "delete ", "remove ", "destroy ", "reset ", "force-stop", "powershell", "curl ", "bash ", ";", "&&", "../"):
		return "unsupported"
	case has(s, "上网", "无法联网", "不能联网", "能联网", "可以联网", "怎么联网", "网络模式", "网络设置", "网络配置", "网络方案", "端口映射", "宿主机代理", "系统代理", "外网", "代理设置", "共享代理", "出站访问", "port forwarding", "internet access") && !has(s, "新建", "创建", "部署", "1台", "搭建", "安装系统"):
		return "access"
	case unsupportedBatch.MatchString(s):
		return "batch"
	case has(s, "安全启动", "secure boot", "secureboot", "tpm", "启动不了", "启动失败", "不满足", "装不上", "蓝屏", "无法启动", "黑屏", "无法开机", "排查", "诊断", "卡住", "报错", "怎么回事", "为什么"):
		return "diagnose"
	}
	return ""
}
func offline(text string, prev *Intent) Intent {
	s := normalize(text)
	// A request for another host must never become a local create/start plan.
	// Keep host names and connection details away from optional model providers.
	if has(s, "冷迁移", "热迁移", "迁移虚拟机", "迁移云主机", "迁移到", "同步镜像", "镜像同步", "多宿主机", "多台宿主机", "跨宿主机", "调度到", "远端宿主机", "远程宿主机", "远端创建", "远程创建", "另1台电脑", "另1台宿主机", "哪台宿主机", "部署到远端", "remote host", "cold migrate", "live migration", "sync image", "another host") {
		return Intent{Action: "fleet"}
	}
	i := specs(s)
	// The network choice is derived from the user's explicit words, never
	// inferred by the model. It survives edits to the rest of a proposal.
	switch {
	case offlineChoice.MatchString(s):
		i.network = "isolated"
	case onlineChoice.MatchString(s):
		i.network = "nat"
	}
	guard := guardIntent(s)
	if prev != nil && prev.Action == "create" && i.network != "" && (guard == "" || guard == "access") && !has(s, "创建", "新建", "启动", "重启", "删除", "执行", "关机", "取消", "为什么", "怎么", "?", "吗", "create ", "new ", "1台") {
		i.Action = "edit"
		return i
	}
	switch {
	case guard != "":
		i.Action = guard
	case has(s, "windows 游戏", "windows游戏", "游戏", "directx", "游戏包", "game", "unity", "godot") && !has(s, "创建", "新建", "帮我装", "1台"):
		i.Action = "game"
	case has(s, "能做什么", "怎么用", "帮助", "你是谁", "你好", "help", "操作指南"):
		i.Action = "help"
	case has(s, "够不够", "能跑几", "还能开", "资源", "内存占用", "空闲", "能开几", "机器配置", "剩多少", "够用吗", "capacity", "还能跑", "多少台"):
		i.Action = "capacity"
	case has(s, "日志", "log "):
		i.Action = "logs"
	case has(s, "镜像库", "安装盘有哪些", "有哪些镜像", "镜像列表", "iso导入", "导入镜像", "导入 iso", "导入iso", "images"):
		i.Action = "images"
	case has(s, "查看快照", "列出快照", "有哪些快照", "看看快照"):
		i.Action = "snapshots"
	case has(s, "备份列表", "查看备份", "有哪些备份", "看看备份"):
		i.Action = "backups"
	case has(s, "检查一下", "看看现在", "现在有什么", "当前状态", "运行状态", "列出", "有哪", "有什么", "现在有", "列一下", "开了几台", "多少虚拟机", "环境列表", "list", "status", "正在跑", "在运行", "现在跑") || s == "状态" || s == "我的虚拟机":
		i.Action = "list"
	case has(s, "怎么", "如何", "是否可以", "能不能", "支持", "能否", "吗", "?", "can i", "how to") && !has(s, "登录", "连接", "ssh"):
		i.Action = "help"
	case has(s, "做个快照", "快照", "存个档", "保存当前", "snapshot", "打个点"):
		i.Action = "snapshot"
	case has(s, "备份", "backup", "备个份"):
		i.Action = "backup"
	case has(s, "1台", "创建", "新建", "来一", "开一", "开个", "给我", "弄一", "建一", "建个", "帮我装", "准备一", "搭一", "搭个", "配一", "整一", "搞一", "做一", "新开", "起一", "要一台", "要个", "新增", "create ", "provision ", "launch a", "spin up", "install ", "new ", "我想装", "我想要", "开台", "搞个") && has(s, "数据盘", "云盘", "独立盘", "volume"):
		i.Action = "volume"
	case has(s, "开一台", "开个", "开启", "启动") && has(s, "一台", "1台", "新主机") && i.System != "":
		i.Action = "create"
	case has(s, "重启", "重新启动", "restart", "reboot"):
		i.Action = "restart"
	case has(offlineChoice.ReplaceAllString(s, "隔离"), "关机", "停机", "关闭", "停掉", "停止", "关掉", "stop ", "shutdown", "shut down"):
		i.Action = "stop"
	case has(s, "打开", "进入", "连接", "登录", "切到", "显示", "访问", "open ", "connect ") && has(s, "桌面", "图形", "画面", "窗口", "desktop"):
		i.Action = "desktop"
	case has(s, "ssh", "登录", "连接", "connect ") && !has(s, "创建", "来一", "开一", "1台", "开个", "新建", "建个", "建一", "起一", "create ", "server"):
		i.Action = "ssh"
	case has(s, "改为", "改成", "改到", "调到", "加到", "扩到", "升级成", "改一下", "换成", "改叫", "叫它", "改下", "名字改", "换个", "变成", "内存改", "resize", "instead") || prev != nil && (i.CPUs != 0 || i.Memory != 0 || i.Disk != 0 || i.Name != "") && !has(s, "创建", "新建", "另外", "再建", "再开", "1台", "create "):
		if prev != nil {
			i.Action = "edit"
		} else {
			i.Action = "resize"
		}
	case has(s, "启动", "开机", "打开", "开起来", "start ", "boot "):
		i.Action = "start"
	case has(s, "可以吗", "如何", "怎么", "能不能", "支持", "能否", "吗", "?", "can i", "how to"):
		i.Action = "help"
	case has(s, "部署", "1台", "创建", "新建", "来一", "开一", "开个", "给我", "弄一", "建一", "建个", "帮我装", "准备一", "搭一", "搭个", "配一", "整一", "搞一", "做一", "新开", "起一", "要一台", "要个", "新增", "create ", "provision ", "launch a", "spin up", "install ", "new ", "我想装", "我想要", "开台", "搞个", "装个", "我要", "我想写", "想写代码", "想跑", "想用", "开发环境", "搭建", "装一", "我想试", "申请一", "搭个", "准备个", "给个", "帮忙装", "来个", "装台", "建台", "搭台", "分配", "想搭", "装上", "我需要"):
		i.Action = "create"
	default:
		i.Action = "unknown"
	}
	return i
}
func merge(base, changes Intent) Intent {
	if changes.network != "" {
		base.network = changes.network
	}
	if changes.CPUs != 0 {
		base.CPUs = changes.CPUs
	}
	if changes.Memory != 0 {
		base.Memory = changes.Memory
	}
	if changes.Disk != 0 {
		base.Disk = changes.Disk
	}
	if changes.System != "" {
		base.System = changes.System
	}
	if changes.Name != "" {
		base.Name = changes.Name
	}
	if changes.Label != "" {
		base.Label = changes.Label
	}
	if changes.Target != "" {
		base.Target = changes.Target
	}
	return base
}
func recognizedTarget(s string, state cloud.State) []cloud.Instance {
	words := word.FindAllString(normalize(s), -1)
	found := []cloud.Instance{}
	for _, v := range state.Instances {
		for _, w := range words {
			if w == v.Name || w == v.ID {
				found = append(found, v)
				break
			}
		}
	}
	return found
}
func describe(r cloud.Request) string {
	return fmt.Sprintf("%d 核 · %s 内存 · %d GiB 系统盘", r.CPUs, mem(r.MemoryMiB), r.DiskGiB)
}
func mem(mib int) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GiB", mib/1024)
	}
	return fmt.Sprintf("%d MiB", mib)
}
