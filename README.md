# MeadowVM

**我在 Mac 上做游戏，怎么知道它在玩家的电脑上跑得怎么样？**

这是 MeadowVM 的起点。我们想让普通人也能用好手边的电脑，在不同系统里开发、试用、排错。你可以用界面操作，也可以让 AI 先拟一份方案，再由你决定如何执行。

项目由 **阿卜里尔（四川）智能科技有限公司** 发起，欢迎社区共同开发。自有代码采用 [MIT 许可](LICENSE)。

[下一步想做什么](ROADMAP.md) · [分享一次试用](https://github.com/HeyMax/MeadowVM/issues/new?template=field-test.md) · [提出一个场景](https://github.com/HeyMax/MeadowVM/issues/new?template=workflow.md) · [English roadmap](docs/roadmap-en.md)

**One laptop, multiple development environments.** Tell Meadow what you need, review the proposed changes, and connect to your new environment. Or use the graphical console and MCP directly. The manager runs on macOS and Linux. Windows users can try the WSL 2 launcher or connect to a Mac they are authorized to use.

[Download the preview](https://github.com/HeyMax/MeadowVM/releases) · [English quick start](docs/english.md) · [安全说明](SECURITY.md) · [拖文件进虚拟机](docs/0.8.md) · [联网和多宿主机](docs/0.6.md) · [选址与迁移](docs/0.7.md) · [参与共创](CONTRIBUTING.md) · [跨系统验收](docs/0.4.md)

![在 Meadow 对话里修改配置并确认创建](docs/screenshots/assistant.png)

一台笔记本就能放下多套开发环境。要写代码，开一台命令行服务器。要看窗口，点「创建 Linux 桌面」。要试 Windows 版游戏，装好系统后，把构建文件直接拖到运行中的虚拟机画面里，在「此电脑」打开只读 USB 盘 MEADOWDROP。应用不会把宿主目录共享给客户机。

当前为 **0.8 开发预览版**，面向一名可信的本机管理员。Apple Silicon 上已用微软原版 ARM64 安装盘装好 Windows 11 专业版，并验证 VirtIO 网卡、桌面登录和独立 HTML 测试页的键鼠输入。旧机如遇安全启动报错，保留原机，在概览中使用原安装盘另建新机。[查看操作方法](docs/windows.md)。Godot x64 游戏已在兼容渲染路径实测计分，默认渲染路径曾异常退出。激活、硬件 3D 加速和游戏性能尚未验证。没有独立显卡直通，也不承诺零延迟。

## 选你的电脑

| 你想做什么 | 下载包 | 第一步 |
| --- | --- | --- |
| Mac 上运行多套系统 | [Mac 通用版](https://github.com/HeyMax/MeadowVM/releases/download/v0.8.0-preview/MeadowVM-mac-universal.zip) | 解压后双击 MeadowVM，首次可能需要 Homebrew 安装 QEMU 和 swtpm |
| Linux 上管理本地虚拟机 | [x86_64](https://github.com/HeyMax/MeadowVM/releases/download/v0.8.0-preview/meadowvm-linux-amd64.tar.gz) 或 [ARM64](https://github.com/HeyMax/MeadowVM/releases/download/v0.8.0-preview/meadowvm-linux-arm64.tar.gz) | 解压后执行 `./install.sh` |
| Windows 上使用 Linux | [WSL 2 说明](desktop/windows/README.md) | 预先初始化 Ubuntu 或 Debian WSL 2，解压对应架构 ZIP 并双击 Start-MeadowVM.cmd |
| Windows 上使用一台自己的 Mac | [MeadowVM Connect](docs/connect.md) | 双击伴侣程序，连接获授权 Mac 的当前屏幕。仍然需要真实的 Mac |

Windows 两条路径提供预览包并做了分项测试，尚未在真实 Windows 主机端到端验收。下载包不包含操作系统、QEMU 或 Windows 密钥。预览版未做 Apple 公证或 Windows 发行签名，请使用可靠来源并核对摘要，或自行从源码构建。

## 第一次打开

点右上角「问 Meadow」，试试“建一台 Debian 编译环境，2 核 2G，叫 paper”。看到方案后还可以说“先用 1 核，内存改成 1024 MiB”。点「创建并启动」，等实际登录成功后再问“怎么连接它”。不想动手配置模型时，直接用内置离线指令。详见[对话、模型选择和 MCP](docs/ai.md)。

![MeadowVM 在 Mac 上运行的 Alpine Linux 桌面](docs/screenshots/desktop.png)

- **Linux 桌面**。默认创建 2 核、1.5 GiB 内存、8 GiB 稀疏系统盘的轻桌面。宿主使用 Python 3、curl、tar 和 SSH 准备 Alpine 签名软件包，安装流程保留所选网络模式。启动后可以使用终端、文件管理器和编辑器。[桌面配置](docs/linux-desktop.md)
- **命令行服务器**。默认 1 核、1 GiB、8 GiB。[镜像库](docs/images.md)按架构筛选 Alpine、Debian、Ubuntu、Fedora、Rocky、AlmaLinux 和 openSUSE。可预下载、离线导入、重新校验与清理。支持等级按具体构建标注。
- **Windows / ISO**。选与宿主架构匹配的正版安装盘。浏览器桌面可使用键鼠、全屏及组合键。[Windows 11 安装和限制](docs/windows.md)
- **macOS 实验环境**。在受支持的 Apple 芯片 Mac 上打开原生窗口，选择 Apple 恢复映像并确认许可。已在 Apple Silicon 上用官方 IPSW 安装 macOS 26.6.2，验证访达桌面、键鼠和冷启动后登录。[使用边界](desktop/macos/guest/README.md)
- **Agent 接入**。在侧栏连接 GPT（Codex）、DeepSeek Harness、Antigravity 和 Claude Code。前三个已经用真实客户端提交方案并点确认创建 Linux 测试机。Claude 只提供配置。[接入说明](docs/agents.md)
- **外部 AI 管理**。CLI 支持启停、截图、输入和只读 ZIP 传包。运行 `meadowvm mcp` 提供默认只读的工具接口，按需单独授予管理权限和指定桌面的访问权。[AI 与游戏测试](docs/ai.md)

## 管理多个环境

在云主机列表选择「批量操作」，可以一次预览并启动、正常关闭或重启多台机器。[批量操作示例](docs/0.5.md)

新建默认允许联网。要使用另一台电脑，在「宿主机」点「添加宿主机」，登记已配置 SSH 密钥的 Mac 或 Linux 工作站。展开虚拟机清单就能打开远端桌面。每台机器独立存储和运行，移除连接会保留远端虚拟机。[联网和多宿主机指南](docs/0.6.md)

在「宿主机」页创建 Linux 云主机，MeadowVM 会比较已登记的电脑并推荐运行位置。还可以把已校验的镜像同步给工作站，或把关机后的 Linux 系统盘和 SSH 身份复制到同架构的可信目标。源机保留，目标默认关机和隔离，请勿同时启动。[操作与验收记录](docs/0.7.md)

![用模拟数据展示已纳管的工作站、创建选址、同步和冷迁移入口](docs/screenshots/dispatch.png)

## 命令行安装

解压预编译包或在源码目录中执行以下命令。源码编译需要 Go 1.23 或更高版本。运行控制面不需要 Node.js、Docker 或外部数据库。

```sh
./install.sh
```

安装器将程序放到 `~/.local/bin/meadowvm`，在 macOS 使用已有 Homebrew、在 Debian / Ubuntu 使用 apt 补齐虚拟化依赖。普通用户运行服务。其他发行版请自行预装 QEMU、qemu-img、UEFI 固件、OpenSSH 客户端及所需的可选组件。

- 在「新建云主机」中选择「命令行服务器」，创建并启动。首次需要下载镜像，可在「镜像库」查看进度。离线环境见[镜像指引](docs/images.md)。
- 「等待 SSH」表示虚拟机已启动但尚未通过登录验证。通过后点「SSH 连接」复制命令，或运行 `~/.local/bin/meadowvm ssh cloud-1`。Alpine 里用 `doas`，Debian 里用 `sudo`。
- 新建默认 NAT，可访问外网、宿主机和局域网，不自动继承代理。不信任的客机请选择隔离或加 `--network isolated`。原有隔离主机关机后可点「联网启动」。给自己的 Web 服务添加本机 TCP 端口映射即可在宿主浏览器访问。
- 在「云盘」中新建和挂载独立空盘，操作时先关机。MeadowVM不会替你格式化磁盘。扩容后仍要在客机内按所选文件系统扩展分区和文件系统。
- 关机后可以创建系统盘快照。恢复快照会覆盖当前系统盘。需要独立副本时创建「备份」，备份含 SSH 私钥，不含数据云盘。还原到原身份仅限原主机已删除、同名主机不存在的情况。不要为验证备份而删除唯一一份重要数据。

## 终端与远程使用

将 `~/.local/bin` 放到 PATH 后可直接用以下命令。

```sh
meadowvm doctor
meadowvm up
meadowvm create devbox 1 1024 8
meadowvm wait devbox 180
meadowvm ls
meadowvm ssh devbox
meadowvm stop devbox
# 等待 meadowvm ls 显示 stopped 后再创建快照
meadowvm snapshot devbox 初始环境
meadowvm status
```

使用 `meadowvm images` 获取可用镜像 ID。用 `meadowvm image download ID` 提前下载到本机，或用 `meadowvm image verify ID` 重新校验。创建时可以追加 `--image ID`。`meadowvm backup devbox 第一份备份` 创建关机备份，`meadowvm backups` 查看状态。仅当原实例不存在时，才可用 `meadowvm recover BACKUP_ID` 还原。等待备份状态为 ready 后再做后续操作。

`meadowvm open` 会重新打开控制台，`meadowvm url` 输出两分钟内有效的一次性本机链接。不要将链接贴到公共频道。服务默认监听 `127.0.0.1:17942`。无桌面 Linux 可先用 `ssh -NT -L 17942:127.0.0.1:17942 user@host` 建立加密隧道，再在服务器运行 `meadowvm url`，到本地浏览器打开。页面内的客户机 SSH 命令应在宿主机运行。

`meadowvm down` 仅停止控制面，运行中的虚拟机会继续占用资源。要释放资源，先逐台正常关机并确认状态，再停服务。控制面重启会按磁盘目录、QMP 身份和实际 SSH 状态重新接管。卸载前先备份数据，确保没有运行中的实例，退出服务后移走应用、命令行程序及同目录的 `.meadowvm-managed`。默认数据保留在 `~/.meadowvm`。移动数据目录可能破坏差量盘的绝对路径引用。

| 配置 | 用途 |
| --- | --- |
| `MEADOWVM_HOME` | 启动前指定绝对数据目录，必须由自己独占、权限 0700 |
| `MEADOWVM_PORT` | 本机端口，默认 17942，0 为自动分配 |
| `MEADOWVM_NO_BROWSER=1` | 只打印一次性链接，不启动浏览器 |
| `MEADOWVM_ACCEL=tcg` | 强制软件模拟，适合兼容性试验，速度通常较慢 |
| `MEADOWVM_FIRMWARE` | 指定本机 ARM64 UEFI 固件 |
| `MEADOWVM_INSTALL_ONLY=1` | 安装 CLI 后暂不启动，方便升级 |

## 开发和验证

```sh
go build -trimpath -o .build/meadowvm ./cmd/meadowvm
go test -race ./...
go vet ./...
./scripts/package.sh
```

使用 release 包时不需要本地 Go。构建包依赖 shasum、tar、zip，macOS 应用另需 Xcode 命令行工具。打包脚本复制程序、安装器、说明、许可和桌面组件对应源码。不会分发镜像、SSH 私钥或真实虚拟机。QEMU 和操作系统镜像由各自上游提供，受各自许可证约束。MeadowVM 自有代码使用 [MIT 许可](LICENSE)，图形控制台含 [noVNC 等第三方组件](web/vendor-licenses/README.md)，各自许可随包提供。

[安全边界](SECURITY.md) · [验证记录](docs/verification.md) · [Linux ARM64 验证方法](docs/linux-test.md) · [API](docs/api.md) · [能力对照与缺口](docs/platform.md) · [界面回归](web/tests/README.md)
