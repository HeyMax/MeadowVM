# 在 Windows 上用 WSL 2 运行 MeadowVM

这份安装包在你自己的 Windows 电脑上运行 Linux 云主机，无需 Mac。需要从 Windows 操作一台已有的 Mac 时，请使用单独的 MeadowVM Connect。

## 首次启动

1. 确认已安装并初始化 WSL 2 的 Ubuntu 或 Debian。启动一次发行版，完成普通 Linux 用户的创建。安装依赖时此用户需有 sudo 权限。
2. 在 Linux 终端运行 `uname -m` 确认架构。显示 `x86_64` 时选择 amd64 包，`aarch64` 时选择 arm64 包。
3. 从可信来源获取 ZIP，在 Windows 本机磁盘上完整解压，双击 `Start-MeadowVM.cmd`。请保留同目录中的安装脚本、二进制和校验清单。
4. 首次缺少 QEMU、OpenSSH 等依赖时，安装器通过 Ubuntu 或 Debian 的 APT 软件源安装。出现 sudo 提示时输入 Linux 密码，输入过程中不会显示字符。完成后会打开默认浏览器。
5. 选择「创建 Linux 桌面」或「命令行服务器」。首次下载镜像和桌面软件需要联网。没有硬件虚拟化加速时会使用软件模拟，启动时间可能明显增加。

重复双击可重新打开本机控制台。安装器优先使用默认的 WSL 2 Ubuntu 或 Debian，再按发行版列表顺序选择已初始化的普通账户。脚本不更改默认发行版、Windows 功能、PowerShell 策略、网络转发或防火墙。

## 遇到问题

- **找不到 WSL 2**。在 Windows 终端运行 `wsl --list --verbose`，确认发行版名称为 Ubuntu、Debian 或对应的版本名称，且 VERSION 为 2。安装和首次初始化见 [微软 WSL 安装说明](https://learn.microsoft.com/zh-cn/windows/wsl/install)。启动器不会替你安装 WSL。
- **PowerShell 拒绝脚本**。入口由系统 Windows PowerShell 使用 `-File` 执行。若设备要求签名或阻止此脚本，请通过管理员认可的方式部署，或改用获准的 Linux 包。启动器不修改或绕过执行策略。
- **校验失败**。重新取得完整 ZIP。不要修改 `install.sh` 的换行。包内 SHA-256 只用于检查完整性，下载时仍要通过独立可信来源核对发布包摘要。
- **控制台未打开**。检查 WSL 是否支持 `--cd`、是否已启用默认的 localhost 转发、是否有其他进程占用本机端口 17942。详见[微软 WSL 网络说明](https://learn.microsoft.com/zh-cn/windows/wsl/networking)。不要把控制台暴露到公网。
- **停机与数据**。默认安装到所选发行版的 `~/.local/bin/meadowvm`，数据在 `~/.meadowvm`。先在云主机里正常关机，再从该发行版运行 `~/.local/bin/meadowvm down` 停止控制面。注销发行版会丢失其中的数据，请提前备份。

## 打包与测试

Windows WSL2 包的根目录应包含以下文件。发行时将本说明改名为 `README-Windows.md`。不需要把测试脚本或 PowerShell 运行时打包。

```text
Start-MeadowVM.cmd
Start-MeadowVM.ps1
README-Windows.md
meadowvm
install.sh
SHA256SUMS
```

每个包只放一份对应架构的 Linux 可执行文件，在包根目录运行 `shasum -a 256 meadowvm install.sh > SHA256SUMS`。入口先在 Windows 预检清单和架构，再复制到 Linux 主目录中新建的私有临时目录，复核文件后执行安装。仅允许格式严格匹配的 IPv4 回环地址。浏览器打开前会检查本机转发，不将登录票据发送给探测请求。脚本不主动记录或打印票据，浏览器自身的记录行为由浏览器设置决定。

在 `desktop/windows` 目录运行 `powershell.exe -NoProfile -File .\Test-MeadowVM.ps1` 进行离线测试。测试只调用 PowerShell 本身，不会启动真实 WSL、安装程序或浏览器。已在 macOS 的便携 PowerShell 7.7.1 下验证列表解析、参数传递、链接白名单、ELF 架构、清单及篡改检测。Windows PowerShell 5.1、真实 WSL 2、APT 安装和浏览器转发仍需在 Windows 实机验证。
