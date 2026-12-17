# 0.2 预览版兼容性记录

本轮于 2026-12-16 至 17 日在 Apple Silicon 上使用 macOS 26.4、QEMU 11.1.3 和 swtpm 0.10.2。桌面与宿主机之间采用本机 Unix 套接字，浏览器和控制台使用一次性票据协商 WebSocket 会话。实际测试仅使用开发专属的隔离环境。

| 场景 | 验收方式 | 结论 |
| --- | --- | --- |
| 快速 Linux 桌面 | 空状态浏览器点击一次，Alpine 3.25.1 ARM64、2 核、1536 MiB、8 GiB。检查 SSH、图形服务及屏幕 | 真机通过。已缓存基础镜像与桌面包时，约 30 秒进入 IceWM。首次下载另计。图形会话为无管理员组的 meadowdesk |
| Alpine 安装光盘 | 原版 standard ARM64 ISO 经过官方摘要校验，读到 tty1、键入命令、全屏、断开和重连 | 浏览器实测通过。实测 1280×800。手动切换图形控制台时不要求 SSH |
| Windows 11 ARM64 | 微软简体中文 ISO、TPM 2.0、2 核、4096 MiB、64 GiB NVMe，真实网页点创建，在光盘引导提示发送一次字符 | 进入简体中文语言选择页，Tab 焦点与鼠标移动可见。未接受许可，未安装、激活或运行游戏。见 [Windows 记录](windows.md) |
| 游戏构建 | 向关机测试机挂载生成的 ZIP，通过第二个只读光盘读取并解压到标准输出 | 客机读到测试标记，主机逐字节校验导入前后的 ZIP 摘要一致。仅证明传输，不能代表 Windows 可运行该游戏 |
| AI 与 MCP | 真实虚拟机内输入测试文本并截图。另测默认只读、拒绝其他实例、点击、PNG 帧 | 通过。没有配置任何外部 AI 账号 |
| Windows 伴侣 | 两种 Windows 架构编译，模拟握手与界面，单次票据、反向数据和断开 | 尚未使用真实 Windows 设备连通 Mac 屏幕共享，也未验收远程 Skydive 使用效果 |
| WSL 2 | PowerShell 解析、清单校验、拒绝错误地址和错误架构 | 模拟测试通过，真实 Windows 与 WSL 2 网络转发未验收 |
| Linux KVM、TCG 和生命周期 | [基线验证](verification.md) 与 [Linux 记录](linux-test.md) | 0.1 真实 Linux ARM64 宿主通过，0.2 新增路径没有覆盖所有 Linux/Intel 物理主机 |

## 开发者复测

使用专用测试目录，勿指向正在使用的环境。先用 `go build -o .build/meadowvm ./cmd/meadowvm` 构建。普通测试需要可绑定回环端口的开发环境。图形测试需要真实 QEMU、OpenSSH、Python 3 和 Playwright Chromium。软件镜像、固件和 Windows 许可证不随仓库分发。

- `go test -race ./...`、`go vet ./...` 检查单测、并发和构建。
- `python3 scripts/workstation-check.py` 要求项目内 .local 测试数据目录存在且没有实例，重启该测试控制面并创建一台轻桌面，保留用于检查。
- `scripts/desktop-iso-check.py` 和 `scripts/mcp-check.py` 使用名为 meadow-screen、指定 SHA-256 的隔离 Alpine live ISO 临时机。前者要求挂载只含测试标记的 BUILD.ZIP。
- `scripts/windows-screen-check.py` 仅针对已校验的指定 Windows 11 ARM64 安装介质和新建空盘。脚本不接受许可，只验证引导。需手工检查截图，测试后在专属目录中回收实例。
- [Web 模拟接口回归](../web/tests/README.md) 与 [图形传输层验证](../web/tests/viewer.md) 分别覆盖状态流和真实 RFB 键鼠事件。

启动时间与磁盘、网络和缓存有关。没有测量端到端显示延迟或任何游戏帧率。
