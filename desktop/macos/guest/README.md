# 独立 macOS 实验环境

本组件仅适用于支持虚拟化的 Apple 芯片 Mac，要求 macOS 14 或更高版本。使用 Apple Virtualization.framework，和普通 QEMU 云主机分开管理。每个 MeadowVM 数据目录只发布一台可启动的 macOS 虚拟机。

## 构建与调用

在仓库根目录执行。目标文件必须不存在。

```sh
desktop/macos/guest/build.sh .build/meadowvm-macos
.build/meadowvm-macos --status
```

将 `meadowvm-macos` 与主程序 `meadowvm` 一起放在同一目录，使用普通用户运行。脚本只为助手签署 `com.apple.security.virtualization` entitlement，签名为本机临时签名，未做 Developer ID 分发签名或公证。

- `--status` 返回一行 JSON。读取硬件能力、签名、已发布的配置及锁状态，不创建数据目录，不打开窗口，不访问网络。状态包括 `available`、`reason`、`installed`、`running`、`installing`、`version`、`progress`、`model`、`error`。进度取当前下载或安装阶段的 0–1 值，下载长度未知时为 0。
- `--check-catalog` 只查询 Apple 官方最新兼容恢复映像元数据，返回版本与主机名。不会调用映像下载或安装流程。
- `--open` 打开原生管理窗口。选择本地 IPSW 或主动查询 Apple 最新兼容版本，核对系统版本、空间和网络。用户自行查看并确认相应的 [Apple 软件许可](https://www.apple.com/legal/sla/)，再在第二个对话框明确选择安装。安装向导和客机内的账号、许可等步骤仍需用户自行处理。

## 存储与网络

私有目录为 `$MEADOWVM_HOME/macos`，默认 `~/.meadowvm/macos`。安装在新的 UUID 目录中完成，成功后才以不允许覆盖的方式写入 `installed.json`。保留机器标识、硬件模型、辅助存储、系统盘、资源配置与可选虚拟网卡地址。下载的 IPSW 以及失败后遗留的工作目录均不会自动删除。管理窗口可以在 Finder 中显示该目录。

系统盘为 64 GiB 稀疏文件，实际空间随客机写入增长。建议使用本机 IPSW 时留出 64 GiB，另需下载时留出 90 GiB。下载和验证可能需要由宿主机访问 Apple。客机默认没有网卡，安装前可以选择 NAT。开启后客机可以访问宿主机、局域网和外网。

窗口在安装、启动或客机运行期间拒绝直接退出。请通过客机 Apple 菜单或窗口里的「请求关机」走正常关机流程。管理程序仅在收到停止事件后释放使用锁。不要强制终止进程、替换数据文件或在虚拟机运行时复制磁盘。

## 验证边界

`desktop/macos/guest/smoke.sh` 以临时目录运行只读状态、锁冲突、异常记录、已有文件保护、符号链接和 HTTPS 地址校验。不会启动图形窗口或 VM，也不会下载 IPSW。受限执行环境中，Virtualization.framework 可能报告虚拟化不可用。

开发验证覆盖 Apple Silicon 构建、签名、上述离线检查和 Apple 官方元数据查询。尚未实际下载或安装 macOS，未验收真实客机画面、首次引导、重启和关机。这些步骤需在合规设备上由用户明确授权后验证。

参考 [Apple 的 macOS 虚拟机开发说明](https://developer.apple.com/documentation/virtualization/running-macos-in-a-virtual-machine-on-apple-silicon)。
