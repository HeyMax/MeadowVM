# 独立 macOS 实验环境

本组件仅适用于支持虚拟化的 Apple 芯片 Mac，要求 macOS 14 或更高版本。使用 Apple Virtualization.framework，和普通 QEMU 云主机分开管理。每个 MeadowVM 数据目录只发布一台可启动的 macOS 虚拟机。

## 构建与调用

在仓库根目录执行。目标文件必须不存在。

```sh
desktop/macos/guest/build.sh .build/meadowvm-macos
.build/meadowvm-macos --status
```

将 `meadowvm-macos` 与主程序 `meadowvm` 一起放在同一目录，使用普通用户运行。脚本只为助手签署 `com.apple.security.virtualization` entitlement，签名为本机临时签名，未做 Developer ID 分发签名或公证。

- `--status` 返回一行 JSON。读取硬件能力、签名、已发布的配置及锁状态，不创建数据目录，不打开窗口，不访问网络。状态包括 `phase`、`available`、`reason`、`installed`、`running`、`installing`、`version`、`progress`、`model`、`error`。`phase` 区分 `idle`、`download`、`install`、`starting`、`running`、`stopping`。进度取当前下载或安装阶段的 0–1 值，下载长度未知时为 0。
- `--check-catalog` 只查询 Apple 官方最新兼容恢复映像元数据，返回版本与主机名。不会调用映像下载或安装流程。
- `--open` 打开原生管理窗口。选择本地 IPSW 或主动查询 Apple 最新兼容版本，核对系统版本、空间和网络。用户自行查看并确认相应的 [Apple 软件许可](https://www.apple.com/legal/sla/)，再在第二个对话框明确选择安装。安装向导和客机内的账号、许可等步骤仍需用户自行处理。

### 可选的命令行安装

阅读并同意适用的 Apple 许可、确认有权安装后，可在本机终端明确选择以下一种方式。命令行不会在已有安装上覆盖，不会启用客机网络，也不会代填设置助理。未加许可参数时直接退出。剩余空间低于建议值时，改在面板里核对。

```sh
.build/meadowvm-macos --install-latest --accept-apple-license
.build/meadowvm-macos --install-file "/完整路径/Restore.ipsw" --accept-apple-license
```

终端按阶段输出进度。安装完成后运行 `--open`，再点「启动 macOS」。下载或安装期间另开管理面板可以查看进度。请将 Mac 接通电源并保持开盖。

## 存储与网络

私有目录为 `$MEADOWVM_HOME/macos`，默认 `~/.meadowvm/macos`。安装在新的 UUID 目录中完成，成功后才以不允许覆盖的方式写入 `installed.json`。保留机器标识、硬件模型、辅助存储、系统盘、资源配置与可选虚拟网卡地址。下载的 IPSW 以及失败后遗留的工作目录均不会自动删除。管理窗口可以在 Finder 中显示该目录。

系统盘为 64 GiB 稀疏文件，实际空间随客机写入增长。建议使用本机 IPSW 时留出 64 GiB，另需下载时留出 90 GiB。下载和验证可能需要由宿主机访问 Apple。客机默认没有网卡，安装前可以选择 NAT。开启后客机可以访问宿主机、局域网和外网。

安装前，窗口会显示 Apple 官方下载主机名，或者本机 IPSW 的路径与文件大小。选中的文件如果被替换或修改，面板会清除选择和许可勾选，要求重新核对。可用空间低于建议值时需要在确认框中特别确认。下载服务给出总长度时，助手还会检查剩余下载量能否放入临时卷和实验目录所在卷。以上容量是预留建议，实际安装需求因版本而异。

安装中断后打开面板或点「刷新」。助手会列出私有目录中最近三份符合文件检查的已下载映像。点「检查并使用」会重新调用 Apple 框架判断兼容性，安装许可仍须自行勾选和确认。重试会创建新的系统盘，不会向旧盘写入，也不会将中断过的安装标记为成功。自己选取的 IPSW 不会作为永久书签保存，必要时需重新选择。

Apple 服务器支持范围请求并给出强 ETag 时，下载以 8 MiB 为一段，最多并发请求 6 段。网络中断或取消后，重新查询并确认相同版本即可尝试续传。重新下载前会复核 Apple 的站点、路径、系统构建号、总长度及 ETag，并重新计算每段 SHA-256，缺损片段重新获取。校验记录只用于本机数据完整性检查。最终映像仍须通过 Apple 框架的版本与硬件兼容性检查，安装过程由 Apple 安装器处理。服务器不提供稳定范围响应时，自动改为单文件下载，该模式无法续传。下载完成、安装成功和客机启动分别展示。

首次启动后在客机中完成设置助理。可切换全屏；默认不捕获主机的系统快捷键，需要时可在客机工具栏手动打开，关机后恢复默认。

窗口在安装、启动或客机运行期间拒绝直接退出。请通过客机 Apple 菜单或窗口里的「请求关机」走正常关机流程。管理程序仅在收到停止事件后释放使用锁。不要强制终止进程、替换数据文件或在虚拟机运行时复制磁盘。

## 验证边界

`desktop/macos/guest/smoke.sh` 以临时目录运行只读状态、锁冲突、异常记录、已有文件保护、符号链接和 HTTPS 地址校验。离线模拟传输还会验证范围响应、版本变化、断点恢复、损坏片段、重试、取消、拒绝覆盖及缺少许可参数时直接退出。不会启动图形窗口或 VM，也不会下载 IPSW。受限执行环境中，Virtualization.framework 可能报告虚拟化不可用。

原生面板测试使用隐藏的 AppKit 窗口，禁止激活或抢占前台。每次运行只在该组件的 `.local/ui.*` 下创建新的临时数据目录，并保留截图。Apple 芯片 Mac 上运行以下命令。

```sh
desktop/macos/guest/panel-test.sh
desktop/macos/guest/panel-test.sh --catalog
```

第一次测试实点网络开关、刷新、恢复映像重检，涵盖文件被替换、无效 IPSW、锁占用、过往中断和容量提示。第二次增加 Apple 官方兼容版本查询，并用真实硬件模型和临时稀疏磁盘验证初建、重新载入、标识一致和显示器绑定。它不会点选许可、下载安装包、运行安装器或启动虚拟机。截图 `fixture-first-start.png` 使用模拟的已安装记录，仅证明界面展示。

### 已验证范围

- 在一台支持虚拟化的 Apple 芯片 Mac 上，经授权从 Apple 官方服务器下载了 macOS 26.6.2（25G83）恢复映像。此次完整下载使用独立的分段传输工具，复核了官方响应的分段 ETag、文件长度和恢复清单，并逐段回读验证了本地数据。
- 已用原生助手的 `--install-file` 路径加载这份完整 IPSW，通过 Apple 安装器完成新系统安装。使用不联网的客机，验证了实际图形输出、键鼠输入、简体中文设置助理、本地账户、访达和应用程序目录。通过管理窗口请求关机，在客机内确认，再从同一系统盘冷启动、重新登录并正常关机。已验证停止后释放使用锁，重启前后虚拟硬件标识一致。
- 源码中的 Swift 分段下载器由 `smoke.sh` 使用模拟传输验证，覆盖重试、续传和内容损坏等情况。尚未用这一版下载器从头到尾下载完整的官方 IPSW，也未实测 NAT 联网、Apple 账户、文件保险箱或其他 macOS 版本。测试账户、凭据和本机验收工具不随组件分发。

参考 [Apple 的 macOS 虚拟机开发说明](https://developer.apple.com/documentation/virtualization/running-macos-in-a-virtual-machine-on-apple-silicon)。
