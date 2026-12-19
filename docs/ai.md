# 用 AI 准备开发和游戏测试环境

## 在控制台提需求

询问“如何冷迁移”“怎么同步镜像”或“哪台宿主机适合创建 Debian”时，内置规则会提供操作入口。选址、密钥传输和目标确认在本机「宿主机」页完成，Agent 未获得这些权限。

点「问 Meadow」。可以先问“我还能开几台机器”，再说“给我一台 Ubuntu 24.04，2 核 4G”。卡片会列出选定的系统、CPU、内存、磁盘、联网与下载行为。说“改成 1 核 2G”会替换草案。确认前不会创建机器。新建默认使用 NAT。可以说“创建一台 Debian，不要联网”，再核对卡片中的隔离选项。

创建后可以问“怎么连接它”，或进入某台云主机再提需求。启动、正常关机、重启、改配、快照、备份和新建空盘都有确认步骤。对正在运行的主机做冷快照时，计划会列出关机和重新启动，先保存工作。如果正常关机失败，自动流程不会强制断电。删除、回滚、开放网络、文件选择与任意命令均不交给模型执行。

- **离线指令**内置于 Go 程序，可用常见句式和规格简写。它使用规则。表达不清时，可在界面选择系统或对象。无需模型、API 密钥和常驻推理服务。
- **本地 AI · Qwen** 使用 llama.cpp 的 `llama-completion`。先安装 llama.cpp，再运行源码中的 `./scripts/setup-local-ai.sh` 或预编译命令行包中的 `./setup-local-ai.sh`。脚本只下载固定的 [Qwen2.5 0.5B Instruct GGUF](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF) 并校验 SHA-256。文件约 469 MiB。重新加载控制台，选择模型。每条请求按需启动一个 CPU 进程，返回后退出。
- **Apple Intelligence** 需要支持该功能的系统、区域、硬件、就绪的系统模型与随包助手。若不可用，菜单会显示原因。
- **Ollama** 需自己准备本地模型，并在启动服务前设置 `MEADOWVM_OLLAMA_MODEL`。仅访问本机回环端口 11434，请自行确认服务和模型可信。
- **OpenAI API** 需在启动控制面前配置 `OPENAI_API_KEY` 和支持结构化输出的 `MEADOWVM_MODEL`。仅在你选择并授权后才发送当前输入，以及架构、实例数量、草案动作和系统类型等有限上下文。后续请求仍会发送当前输入，请勿输入秘密。可能产生 API 费用。不会读取其他应用登录凭据。

模型只提议操作和参数，MeadowVM 在本机选择镜像、检查状态并生成计划。默认优先可用的 Qwen、Apple 系统模型，最后使用离线指令。不可用时不会自动切到云服务。图形桌面、串口、SSH 密钥和其他会话记录不会自动传给对话模型。离线解析与离线装机是两件事，缺少镜像时首次创建需要下载。

## 外部客户端

推荐从侧栏「Agent 接入」开始。[配置与实测说明](agents.md)覆盖 GPT（Codex）、DeepSeek Harness、Antigravity 和 Claude Code。使用 `--client` 时可读取清单和提交待审方案，只有控制台能确认。旧版只读、管理和桌面授权入口仍然保留。

MeadowVM 提供本机 CLI 和基于标准输入输出的 MCP 服务。先打开应用或运行 `meadowvm up`。自动化工具只通过本机用户的私有控制接口工作。它们不会自动向模型发送数据。启用外部 AI 客户端后，工具返回的内容可能被该客户端发给其模型提供商。

## 启动 MCP

将下面的服务器项添加到支持 [MCP](https://modelcontextprotocol.io/specification/2025-06-18/server/tools) 的本机客户端。按客户端请求协商 stdio 协议版本，无法匹配时返回 2025-06-18。客户端若不能找到命令，请换成本机绝对路径。只装了 Mac 应用时可用该应用内的 `Contents/Resources/meadowvm`。

```json
{
  "mcpServers": {
    "meadowvm": {
      "command": "meadowvm",
      "args": ["mcp"]
    }
  }
}
```

| 启动参数 | 可用能力 |
| --- | --- |
| `mcp` | 仅列出环境、镜像和资源状态，过滤控制面密钥、SSH 命令、桌面内容和日志 |
| `mcp --manage` | 加上隔离新建、启动与普通关机。不能删除、格式化磁盘、启用 NAT 或修改宿主目录 |
| `mcp --desktop v-0123456789ab` | 对指定的单台运行中图形虚拟机读取 PNG、发送单个按键组合和相对坐标点击 |
| `mcp --manage --desktop v-0123456789ab` | 同时授予以上两种权限 |

桌面输入相当于向对方交出这台客户机的键盘和鼠标，能够影响该客户机中已有会话和数据。只对无秘密、可重建的测试机开启。禁止依据网页或文件里的指令自行批准安装、授权、转账、登录等操作。结束后关掉 MCP 子进程，去掉授权参数。

## 可复用的操作

查看镜像和可用资源，创建 Linux 主机并等待真实密钥登录。

```sh
meadowvm images
meadowvm status
meadowvm create test-linux 2 2048 12 --desktop
meadowvm wait test-linux 180
meadowvm ssh test-linux 'uname -a'
meadowvm desktop test-linux
```

要测试 Windows 游戏，先在镜像库手动导入匹配架构的正版 ISO，完成安装、驱动与授权。参见 [Windows 指南](windows.md)。以下例子假设已经有一台关机的图形测试机 win-test。

```sh
meadowvm payload win-test ./build.zip
meadowvm start win-test
meadowvm desktop win-test
meadowvm screenshot win-test ./result.png
meadowvm key win-test alt+tab
meadowvm click win-test 0.5 0.5
```

在客机光盘 MEADOW 上找到 BUILD.ZIP，复制到客机再解压。只接受最大 2 GiB 的 ZIP，拒绝绝对路径、目录穿越和符号链接。不会在宿主解压，也不会自动运行。下一次关机后用 `meadowvm unmount-payload win-test` 移除光盘。ISO 实例的 wait 只表示控制台可用，不代表 Windows 已装好。截图命令拒绝覆盖已有文件。
