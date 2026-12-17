# 用 AI 准备开发和游戏测试环境

MeadowVM 提供本机 CLI 和基于标准输入输出的 MCP 服务。先打开应用或运行 `meadowvm up`。自动化工具只通过本机用户的私有控制接口工作。它们不会自动向模型发送数据。启用外部 AI 客户端后，工具返回的内容可能被该客户端发给其模型提供商。

## 启动 MCP

将下面的服务器项添加到支持 [MCP](https://modelcontextprotocol.io/specification/2025-06-18/server/tools) 的本机客户端。标准输入输出协议版本为 2025-06-18。客户端若不能找到命令，请换成本机绝对路径。只装了 Mac 应用时可用该应用内的 `Contents/Resources/meadowvm`。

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
| `mcp --manage` | 加上新建、启动与普通关机。不能删除、格式化磁盘、启用 NAT 或修改宿主目录 |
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
