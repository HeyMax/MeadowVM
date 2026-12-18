# 把 MeadowVM 接给 AI 助手

先启动 MeadowVM，在侧栏打开「Agent 接入」。选客户端，按卡片提示复制命令或配置。每台电脑的程序路径不同，请使用这台机器实际生成的内容。终端也可以执行 `meadowvm agents` 查看所有选项。建议先用一次性测试机试用。

## 三步验收

1. 新开客户端会话，说“用 MeadowVM 查看我的虚拟机和可用镜像”。在 MeadowVM 点「检查连接」，确认有最近握手和 `environment_list` 调用。仅检测到安装、仅复制配置都不算接通。
2. 说“请用 MeadowVM 提交一份创建计划，建一台名为 build-lab 的 Alpine 主机，1 核 1 GiB，系统盘 8 GiB。先不要执行”。模型要先读取实际镜像 ID。客户端可能另行要求授权 MCP 工具。提交成功时返回 requestId 和 pending。
3. 回到控制台，核对目标、配置和影响。点「创建并启动」后查看进度，或者直接拒绝。提交的方案三分钟后失效。客户机显示 SSH 就绪后，可在终端执行 `meadowvm ssh build-lab hostname`，核对返回的主机名。

## 四个客户端

### GPT 通过 Codex

使用登录 ChatGPT 账号的 Codex CLI 或 Codex 桌面客户端。普通 ChatGPT 对话不会因为 Codex 的本机配置就自动获得这些工具。终端可直接使用 [Codex MCP](https://developers.openai.com/codex/mcp) 的注册命令。

```sh
codex mcp add meadowvm -- "$HOME/.local/bin/meadowvm" mcp --client codex
codex mcp get meadowvm
```

按需用 `codex mcp remove meadowvm` 移除。若只装了 Mac 应用，使用接入页显示的应用内可执行文件路径。

### DeepSeek Harness

退出桌面客户端，在终端执行 `meadowvm agents install deepseek`。它只向已有的桌面配置目录添加一项，保留原配置的本机私有副本。重新打开 Harness。若该文件格式不支持安全合并，可用 `meadowvm agents deepseek` 输出的插入项手动合并到 `~/.dsh/profiles/desktop/cordis.patch.yml`，不要复制第二个同名条目。

使用 [Harness 的 MCP 客户端](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/mcp/mcp-client/README.md) 时，单独的命令行会话也可以用 `dsh headless --patch ./meadowvm.yml` 加载。实测的 headless 版本默认不加载桌面账户和凭据组件。仅在你信任的本机测试配置中，才考虑通过 Harness 自带服务启用这几项。请勿将密钥放进 MCP 配置。

```yaml
- id: authorization
  disabled: false
- id: credentials
  disabled: false
- id: deepseek-account
  disabled: false
```

移除时仅删除包含 `mcp-meadowvm` 的插入项。不要覆盖之后做过的其他修改。

### Google Antigravity

退出客户端后运行 `meadowvm agents install antigravity`。该命令在 `~/.gemini/config/mcp_config.json` 中合并 `mcpServers.meadowvm`，不改其他服务。重新加载连接。也可以只把 `meadowvm agents antigravity` 的输出合并到可信项目的 `.agents/mcp_config.json`。项目级配置受工作区信任设置约束。参见 [Antigravity MCP 配置](https://antigravity.google/docs/mcp)。

移除时用 `agy mcp remove meadowvm`，或从原文件仅移除该项后重新加载。

### Claude Code

提供 [Claude Code 的 stdio 配置](https://code.claude.com/docs/en/mcp)，本轮未用 Claude 账户登录或测试。若需要，用户可自行执行。

```sh
claude mcp add --transport stdio --scope user meadowvm -- "$HOME/.local/bin/meadowvm" mcp --client claude
```

## 工具和权限

这些客户端使用 `meadowvm mcp --client <名称>`。它独立于原来的 `meadowvm mcp` 纯只读模式。四种接入都不允许混用 `--manage` 或 `--desktop`。

| 工具 | 允许的内容 |
| --- | --- |
| environment_list | 主机规格、架构、镜像及实例状态、Windows 安装条件。没有会话密钥、SSH 命令、宿主目录、串口日志或屏幕 |
| environment_propose | 提交单台虚拟机的创建、启停、重启、改配、冷快照或备份方案。新建使用明确的 Linux 镜像或已导入的 Windows 安装盘，后者只引导安装程序 |
| environment_request_status | 用当前连接标签和指定 requestId 回读阶段，不能代用户确认 |

新建提案默认使用 NAT，可指定 `network=isolated`。管理员确认前请检查网络范围。修改已有实例网络的权限不随创建权限授予。

安装盘实例仅允许启停与重启等受支持操作。macOS 安装、驱动选择、已有主机网络切换、删除和回滚不在 Agent 工具中。启动已配置 NAT 的实例仍会沿用既有网络设置。将正在运行的 Linux 主机改配、快照或备份可能需要正常关机再启动，先保存工作。确认时会再检查对象和规格，状态发生变化需重提。正在执行的任务不会因为关闭浏览器被取消。

接入记录、请求及审批结果保存在控制面进程内，重启会清空。客户端名称由启动参数声明，只作显示用途。外部客户端可将工具结果发给其模型，实例名不要包含秘密。控制台权限检查限制的是这三个工具，同一系统用户的其他程序若已获得文件、终端或浏览器权限，仍可能直接操作本机。不要把不受信任的 Agent 加入个人工作区。
