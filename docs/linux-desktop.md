# 一键 Linux 桌面

在 MeadowVM 主界面选择一键创建 Linux 桌面，等待安装完成，随后打开图形控制台。新主机采用 Alpine 3.25.1、IceWM、Xorg、xterm、PCManFM 文件管理器和 Mousepad 文本编辑器。首次进入时已经打开终端。在壁纸上点右键可以选择终端、文件或编辑器。

## 运行条件

- 宿主机已有 MeadowVM、QEMU、OpenSSH 客户端、Python 3（标准库）、curl 和 tar。使用源码中的脚本时还需 POSIX sh。
- 客机必须是用 `alpine-3.25.1` 云镜像创建、支持图形显示的实例。建议 2 核、1024 MiB 内存、6 GiB 系统盘。脚本会核对实例 ID、镜像、桌面标记和运行状态。普通云主机、安装 ISO 和 Windows 不进入该安装流程。
- 首次使用需要宿主机通过 HTTPS 访问 Alpine 官方镜像站。桌面软件的下载量与版本、架构有关。一次 ARM64 实测传输了约 130 MiB 的索引与软件包，另需预先获取系统基础镜像。
- 图形桌面在客机内运行。浏览器只需访问本机管理地址，运行时无需 Node.js 或第三方 CDN。

## 仅给自己指定的实验机安装

在源码仓库根目录执行。若 `meadowvm` 不在 PATH 中，请先将 `MEADOWVM_BIN` 指向已安装程序的绝对路径，并在以下示例中用该路径调用 CLI。使用自定义数据目录时，CLI 与脚本须设置相同的 `MEADOWVM_HOME`。

```sh
meadowvm up
meadowvm create my-desktop 2 1024 6 --image alpine-3.25.1 --desktop
meadowvm wait my-desktop 150
sh scripts/linux-desktop.sh --install my-desktop
meadowvm desktop my-desktop
```

`--desktop` 只声明图形设备。单独运行脚本时，`--install` 会在指定客机安装桌面包、创建专用账号并注册客机自己的 OpenRC 服务。重复运行会沿用已有软件和用户设置。脚本也接受实例 ID。使用独立脚本时，可设置 `MEADOWVM_WALLPAPER=/absolute/path/image.xpm` 指定不超过 4 MiB 的可信本地 XPM 文件。壁纸在下次启动图形会话时生效。

```sh
# 先保存图形会话中打开的文件。停止桌面不会关闭客机或删除磁盘。
sh scripts/linux-desktop.sh --stop my-desktop
sh scripts/linux-desktop.sh my-desktop
```

客机正常重启后，OpenRC 会自动恢复桌面。若只想手动启动，可执行 `meadowvm ssh my-desktop 'doas rc-update del meadowvm-desktop default'` 取消下次开机启动。再次执行 `--install` 会恢复该设置。脚本不会给宿主机登记登录项或后台服务。

## 网络与账户边界

1. 宿主机通过 `https://dl-cdn.alpinelinux.org/alpine/v3.25/` 获取 main 与 community 的签名索引。客机自带的 apk 在离线模式下根据索引计算依赖。宿主机只接受格式匹配的包名，按固定的官方 HTTPS 地址获取文件，经当前实例的 SSH 通道传入。
2. 安装命令使用 `apk add --no-network`，保留 apk 的签名验证。安装流程不会修改客机软件源，也不会修改已经选择的网络模式、暴露 X11 端口或创建网络共享。新建默认 NAT。选择隔离模式时桌面应用无法访问互联网。即便包文件已缓存，新客机仍需要宿主机刷新官方索引。
3. 图形会话的用户是 `meadowdesk`，独立家目录为 `/home/meadowdesk`，登录 shell 为 `/sbin/nologin`，不加入 wheel 或 sudo 组。无需设置桌面密码。进入控制台即能访问这个普通用户的会话，请妥善保护本机账号和控制台地址。管理员操作走 `meadowvm ssh my-desktop`，以云镜像的 `alpine` 账号配合 `doas` 执行。
4. Xorg 在客机内由系统服务管理，使用运行时生成的 Xauthority 凭据并关闭 TCP 监听。IceWM、终端及文件管理器在普通用户下运行。控制台的 RFB 流量经过每台虚拟机专用的 Unix socket 和一次性 WebSocket 票据。断开浏览器时，已运行的程序继续留在客机中。

## 故障排查

- **安装中断**。查看控制台的安装状态。使用一键创建时，详细日志在 `$MEADOWVM_HOME/setup-实例ID.log`，默认数据目录为 `~/.meadowvm`。检查主机网络、可用磁盘和 Python 3、curl、tar、SSH，再重试。桌面安装包缓存位于 `$MEADOWVM_HOME/desktop-cache/v3.25/`。若 apk 报告缓存包损坏，停止正在进行的安装后，移走对应文件再重试，不要跳过签名校验。
- **控制台显示文本登录页**。先确认创建的是带桌面设备的 Alpine 云主机。随后通过 SSH 执行 `doas rc-service meadowvm-desktop status` 和 `doas tail -40 /run/meadowvm-ui/xorg.log`。桌面会话日志位于客机的 `/var/log/meadowvm-ui.log`。仅预置图形设备的裸实例还需要安装桌面。
- **输入焦点**。先单击远程桌面的画布再输入。组合键按钮会把 Ctrl+Alt+Delete 交给客机。若桌面失去响应，请优先用 SSH 查看状态，保存工作后再重启图形会话。
- **语言和硬件范围**。默认界面为英文，未预装中文输入法或浏览器。实际验证环境为 Apple Silicon、Alpine 3.25.1 ARM64、virtio-gpu 和 QEMU USB 键盘/触控板。x86-64 的桌面图形驱动及其他发行版需要独立验收。
