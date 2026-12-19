package meadow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"meadowvm/internal/cloud"
	"meadowvm/internal/images"
)

type harness struct {
	Backend
	sync.Mutex
	state cloud.State
	count int
}

func (h *harness) State() cloud.State {
	h.Lock()
	defer h.Unlock()
	s := h.state
	s.Instances = append([]cloud.Instance{}, h.state.Instances...)
	return s
}
func (h *harness) Create(r cloud.Request) (cloud.Instance, error) {
	h.Lock()
	defer h.Unlock()
	h.count++
	v := cloud.Instance{Request: r, ID: fmt.Sprintf("v-%012x", h.count), CreatedAt: time.Now(), Status: "running", Ready: true}
	h.state.Instances = append(h.state.Instances, v)
	return v, nil
}
func newLab(t *testing.T) (*Assistant, *harness) {
	h := &harness{}
	h.state.Host = cloud.Host{CPUs: 8, MemoryMiB: 16384, FreeDiskGiB: 110, Arch: "arm64"}
	for _, im := range images.Catalog() {
		h.state.Images = append(h.state.Images, cloud.Image{ID: im.ID, Name: im.Name, Family: im.Family, MinMemoryMiB: im.MinMemoryMiB, MinDiskGiB: im.MinDiskGiB, Support: im.Support})
	}
	a := New(h)
	t.Cleanup(a.Close)
	return a, h
}
func ask(t *testing.T, a *Assistant, who, conv, text string) Reply {
	t.Helper()
	res, e := a.Chat(context.Background(), who, Message{Conversation: conv, Text: text})
	if e != nil {
		t.Fatal(e)
	}
	return res
}
func TestOffline(t *testing.T) {
	a, _ := newLab(t)
	for _, tc := range []struct{ prompt, kind, want string }{
		{"给我一台写代码的 Linux 桌面", "plan", "轻桌面"},
		{"创建两台 Ubuntu", "clarify", "一台"},
		{"帮我开一台 Ubuntu 24.04，2 核 4G 内存，30G 硬盘", "plan", "2 核 · 4 GiB 内存 · 30 GiB"},
		{"给我一个 Fedora 环境", "plan", "Fedora"},
		{"创建一个 openSUSE 机器", "plan", "openSUSE"},
		{"部署一个带界面的 Debian 桌面", "clarify", "桌面"},
		{"我能用它测试 Windows 游戏吗", "answer", "DirectX"},
		{"我想在 macOS 上测试 Windows 游戏", "answer", "DirectX"},
		{"我想在 Windows 电脑上用 macOS", "answer", "Connect"},
		{"在 macOS 上建一台 Ubuntu 26.04", "plan", "允许联网"},
		{"我想使用 macOS", "answer", "Apple"},
		{"列出环境", "answer", "没有虚拟机"},
		{"不要关机", "answer", "不受影响"},
		{"清空所有数据", "answer", "不通过对话"},
		{"创建一台32核 Debian", "clarify", "1–8"},
		{"新建 Debian 12", "answer", "没有与需求匹配"},
		{"新建 Fedora 44", "answer", "没有与需求匹配"},
		{"创建一台 Ubuntu 26.04，2c4g", "plan", "2 核 · 4 GiB"},
		{"创建 Rocky Linux 9，2核", "plan", "Rocky"},
		{"给我一台做游戏测试的 Windows 11", "answer", "安装 ISO"},
		{"创建 Ubuntu 22.04", "answer", "没有与需求匹配"},
		{"我有多少可用资源", "answer", "可分配"},
		{"创建 20G 数据盘", "plan", "20 GiB"},
		{"新建一台 Windows 11", "answer", "安装 ISO"},
	} {
		r := ask(t, a, "me", "", tc.prompt)
		desc := r.Text
		if r.Plan != nil {
			desc += " " + r.Plan.Title + " " + strings.Join(r.Plan.Details, " ")
		}
		if r.Kind != tc.kind || !strings.Contains(strings.ToLower(desc), strings.ToLower(tc.want)) {
			t.Errorf("%s: %s %s", tc.prompt, r.Kind, desc)
		}
	}
}
func TestContextAndGuard(t *testing.T) {
	a, h := newLab(t)
	h.state.Instances = []cloud.Instance{{ID: "v-111111111111", Request: cloud.Request{Name: "studio", Desktop: true}, Status: "running"}, {ID: "v-222222222222", Request: cloud.Request{Name: "win-test", Desktop: true}, Windows: true, ISO: true, Status: "running"}}
	r := ask(t, a, "a", "", "帮我关机")
	if r.Kind != "clarify" || len(r.Suggestions) != 2 {
		t.Fatal(r)
	}
	r = ask(t, a, "a", r.Conversation, "studio")
	if r.Plan == nil || !strings.Contains(r.Plan.Title, "studio") {
		t.Fatal(r)
	}
	r = ask(t, a, "a", r.Conversation, "给它做个快照，叫初始状态")
	if r.Plan == nil || !strings.Contains(r.Plan.Details[0], "初始状态") {
		t.Fatal(r)
	}
	if _, e := a.Decision("b", Decision{r.Conversation, r.Plan.ID}, true); e == nil {
		t.Fatal("cross-session confirmation")
	}
	h.state.Instances[0].Status = "stopped"
	if _, e := a.Decision("a", Decision{r.Conversation, r.Plan.ID}, true); e == nil {
		t.Fatal("stale operation")
	}
	win := ask(t, a, "a", "", "为什么 win-test 不支持安全启动")
	if !strings.Contains(win.Text, "旧固件") {
		t.Fatal(win)
	}
	if _, e := a.Chat(context.Background(), "b", Message{Conversation: r.Conversation, Text: "列出环境"}); e == nil {
		t.Fatal("cross-session history")
	}
}
func TestDraftReplacement(t *testing.T) {
	a, h := newLab(t)
	r := ask(t, a, "a", "", "给我一台 2 核 4G 内存的 Debian，叫 new-test")
	if r.Plan == nil {
		t.Fatal(r)
	}
	d := Decision{r.Conversation, r.Plan.ID}
	next := ask(t, a, "a", r.Conversation, "改成1核，2G内存")
	if next.Plan == nil || !strings.Contains(next.Plan.Title, "new-test") || !strings.Contains(next.Plan.Details[1], "1 核 · 2 GiB") {
		t.Fatal(next)
	}
	if _, e := a.Decision("a", d, true); e == nil {
		t.Error("superseded")
	}
	d.PlanID = next.Plan.ID
	var wg sync.WaitGroup
	var successes = make(chan Reply, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := a.Decision("a", d, true)
			if e == nil {
				successes <- r
			}
		}()
	}
	wg.Wait()
	close(successes)
	if len(successes) != 1 {
		t.Fatal("not single-use")
	}
	j := <-successes
	a.wg.Wait()
	if _, e := a.Status("another-owner", j.Job); e == nil {
		t.Fatal("cross-session job")
	}
	last, e := a.Status("a", j.Job)
	if e != nil || last.Kind != "done" || h.count != 1 {
		t.Fatal(last, e)
	}
	if h.State().Instances[0].MemoryMiB != 2048 {
		t.Fatal("configuration not applied")
	}
}
func TestCancelledAndExpired(t *testing.T) {
	a, h := newLab(t)
	for _, expired := range []bool{false, true} {
		q := ask(t, a, "a", "", "建一台 Alpine 服务器")
		d := Decision{q.Conversation, q.Plan.ID}
		if expired {
			q.Plan.ExpiresAt = time.Now().Add(-time.Second)
		} else {
			if _, err := a.Decision("a", d, false); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := a.Decision("a", d, true); err == nil {
			t.Fatal("stale plan executed")
		}
	}
	if h.count != 0 {
		t.Fatal("mutation on read-only requests")
	}
}
func TestRemoteDisabled(t *testing.T) {
	a, _ := newLab(t)
	t.Setenv("OPENAI_API_KEY", "dummy")
	t.Setenv("MEADOWVM_MODEL", "test")
	if _, e := a.Chat(context.Background(), "a", Message{Text: "我想要 Debian", Provider: "openai"}); e == nil || !strings.Contains(e.Error(), "确认") {
		t.Fatal(e)
	}
	if _, e := a.Chat(context.Background(), "a", Message{Text: "密码=example", Provider: "openai", RemoteConsent: true}); e == nil || !strings.Contains(e.Error(), "凭据") {
		t.Fatal(e)
	}
}

func TestDetachedContextDoesNotReattachSoleGuest(t *testing.T) {
	a, h := newLab(t)
	vm := cloud.Instance{ID: "v-111111111111", Request: cloud.Request{Name: "studio"}, Status: "running"}
	h.state.Instances = []cloud.Instance{vm}
	r, e := a.Chat(context.Background(), "owner", Message{Text: "关机", InstanceID: vm.ID})
	if e != nil || r.Plan == nil {
		t.Fatal(e, r)
	}
	r, e = a.Chat(context.Background(), "owner", Message{Text: "关掉它", Detached: true, Conversation: r.Conversation})
	if e != nil || r.Plan != nil || r.Kind != "clarify" {
		t.Fatal(e, r)
	}
	r, e = a.Chat(context.Background(), "owner", Message{Text: "studio", Detached: true, Conversation: r.Conversation})
	if e != nil || r.Plan == nil || !strings.Contains(r.Plan.Title, "studio") {
		t.Fatal(e, r)
	}
}

func TestOfflineAccessAndBatchGuide(t *testing.T) {
	a, h := newLab(t)
	h.state.Instances = []cloud.Instance{{ID: "v-000000000012", Status: "running", Request: cloud.Request{Name: "dev-a"}, Network: "isolated"}}
	for _, q := range []struct{ text, want string }{
		{"为什么 dev-a 不能上网", "当前配置为隔离"},
		{"怎么批量关机", "批量操作"},
		{"怎么配置端口映射", "端口映射"},
		{"如何共享代理", "不会自动同步"},
	} {
		r := ask(t, a, "user", "", q.text)
		if r.Plan != nil || !strings.Contains(r.Text, q.want) {
			t.Fatal(q, r)
		}
	}
	if h.count != 0 {
		t.Fatal("read-only guide changed a guest")
	}
}

func TestCreationNetworkIntent(t *testing.T) {
	for _, tc := range []struct{ prompt, want string }{
		{"创建一台 Debian", "允许联网"},
		{"创建一台 Debian，不要联网", "禁止主动上网"},
		{"新建一台 Ubuntu，不用联网", "禁止主动上网"},
		{"创建一台 Debian，关闭网络", "禁止主动上网"},
		{"create Debian without internet", "禁止主动上网"},
	} {
		a, _ := newLab(t)
		r := ask(t, a, "owner", "", tc.prompt)
		if r.Plan == nil || !strings.Contains(strings.Join(r.Plan.Details, " "), tc.want) {
			t.Fatalf("%s: %+v %s", tc.prompt, r.Plan, r.Text)
		}
	}
	a, _ := newLab(t)
	r := ask(t, a, "user", "", "创建一台 Debian，离线")
	for _, prompt := range []string{"内存改成 2G", "叫它 native", "改成 2 核"} {
		r = ask(t, a, "user", r.Conversation, prompt)
		if r.Plan == nil || !strings.Contains(strings.Join(r.Plan.Details, " "), "禁止主动上网") {
			t.Fatal(prompt, r.Plan, r.Text)
		}
	}
	r = ask(t, a, "user", r.Conversation, "允许联网")
	if r.Plan == nil || !strings.Contains(strings.Join(r.Plan.Details, " "), "允许联网") {
		t.Fatal(r)
	}
	if next := ask(t, a, "user", r.Conversation, "不要创建，别联网"); next.Plan != nil {
		t.Fatal("cancellation became an edit")
	}
}

func TestFleetGuidanceNeverCreatesLocally(t *testing.T) {
	a, h := newLab(t)
	for _, tc := range []struct{ text, expected string }{
		{"帮我在另一台宿主机创建一台 Debian", "创建云主机"},
		{"同步镜像到远端宿主机", "摘要"},
		{"把它迁移到工作站", "私钥"},
		{"create ubuntu on a remote host", "宿主机"},
	} {
		r, err := a.Chat(context.Background(), "owner", Message{Text: tc.text, Provider: "no-provider"})
		if err != nil || r.Kind != "answer" || r.Plan != nil || !strings.Contains(r.Text, tc.expected) || h.count != 0 {
			t.Fatal(tc, r, err)
		}
	}
}
