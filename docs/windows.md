# Windows 11 图形安装与验证范围

MeadowVM 的 Windows 模式为实验性功能。请使用与宿主机架构一致的正版安装介质，并自行确认授权和硬件兼容性。MeadowVM 不附带微软镜像、产品密钥或第三方驱动，不代用户接受许可、激活系统或绕过安装检查。

**如果旧实例提示“这台电脑必须支持安全启动”**，先保留原机，在镜像库点击「准备安全启动」。看到「安全启动固件已就绪」后，从同一张 Windows ISO **新建**实例。更新软件、准备固件和重启旧实例都不会改写旧实例的 UEFI 变量、TPM 或磁盘。不要删除、改名或互换这些文件。若旧实例已有数据，请先独立备份。

## 使用自己的安装介质

1. 在 Apple Silicon 或 ARM64 Linux 宿主上下载 [微软官方 Windows 11 Arm64 ISO](https://www.microsoft.com/zh-cn/software-download/windows11arm64)。在 x86_64 Linux 宿主上选择 [微软官方 x64 ISO](https://www.microsoft.com/zh-cn/software-download/windows11)。请使用官方页面的版本和语言选项，短期下载链接到期后需从官网重新获取。
2. 在 macOS 上运行 `shasum -a 256 /path/to/Windows11.iso`，在 Linux 上运行 `sha256sum /path/to/Windows11.iso`，与下载页「验证你的下载」中同版本、同语言、同架构的散列值逐字核对。安装镜像最大为 12 GiB，导入会保存一份本地副本。
3. 确认 `meadowvm doctor` 的 `problem` 和 `windowsProblem` 为空。需要本机架构的 QEMU、`qemu-img`、`swtpm` 和匹配的 EDK2 固件对。Debian/Ubuntu 的 ARM64 宿主通常使用 `qemu-system-arm qemu-utils qemu-efi-aarch64 swtpm`，x86_64 使用 `qemu-system-x86 qemu-utils ovmf swtpm`。Mac 可通过 Homebrew 安装 `qemu swtpm`。安全固件准备还需要 macOS 自带的 `/usr/bin/tar` 或 Linux 的 `tar`、`xz-utils`。Apple Silicon 建议用当前 QEMU，硬件加速的安全启动机型要求支持 `virt-9.2`。
4. 运行 `meadowvm up`。在「镜像与 ISO 安装」选择「准备安全启动」，等待 `secureBootProblem` 及 `secureBootError` 为空。拖入镜像文件，勾选「这是 Windows 安装盘」，也可以执行 `meadowvm import /path/to/Windows11.iso --windows`。从该介质创建云主机，至少分配 2 核、4 GiB 内存和 64 GiB 系统盘。保证实际物理存储有充足余量。
5. 创建后立即进入「桌面」。在黑屏上出现 `Press any key to boot from CD or DVD` 时按一次普通字母键，固件徽标阶段按键可能过早。如果错过提示进入 UEFI Shell，请重启这台安装机，在提示出现后按键。安装程序需要用户自行确认版本、许可和分区。确认 Windows 已完成安装后，正常关机并在概览中「卸载安装盘」，再次开机从系统盘引导。卸载后不会再自动挂载原安装盘。
6. 默认隔离网络禁止出站。部分 Windows 版本的首次设置要求联网或微软帐户。仅在有明确需求且了解影响时启用 NAT。网络模式无法补齐来宾缺失的网卡驱动。

## 虚拟硬件

| 设备 | Windows 模式 |
| --- | --- |
| 处理器 | 使用宿主机本地架构。硬件加速使用 host CPU，纯软件模拟使用 max。 |
| 启动固件 | 只读 UEFI 代码盘及实例专用的可写 `uefi-vars-secure.fd`（旧版保留 `uefi-vars.fd`）。 |
| 存储 | 独立稀疏 QCOW2 作为 NVMe 系统盘。只读 USB 安装光盘，另可挂载独立的只读数据光盘。 |
| 键鼠 | xHCI、USB 键盘及绝对坐标 USB 平板。 |
| 显示 | ARM64 使用 ramfb。x86_64 使用 VGA。控制台的 RFB 服务仅监听私有 Unix socket，不暴露 TCP VNC 端口。 |
| TPM | 每个实例有独立的 `swtpm --tpm2` 进程及 `tpm/` 状态目录。ARM64 使用 TIS，x86_64 使用 CRB，连接经私有套接字对。 |
| 网络 | e1000e。是否内置对应驱动取决于来宾版本和架构。 |

## 固件来源与隔离

安全模式使用固定版本的 [Debian 13 EDK2](https://packages.debian.org/trixie/qemu-efi-aarch64) 代码和微软证书预登记模板。首次点击准备时从 Debian 官方 HTTPS 仓库下载完整发行包，核对包大小和 SHA-256 后只提取下表中的固件、变量模板、`copyright` 与 `README.Debian`。解出的四个文件逐个校验，校验通过后才将目录原子移入用户固件库。程序不会执行 Debian 软件包脚本，也不会安装或使用测试密钥。发布包不包含这些固件。EDK2 主体许可证为 BSD-2-Clause-Patent，其他组件以软件包所附版权文件为准。

| 架构 | 官方包 | 只读代码与初始变量 | 包 SHA-256 |
| --- | --- | --- | --- |
| ARM64 | [qemu-efi-aarch64 2025.02-8+deb13u1](https://deb.debian.org/debian/pool/main/e/edk2/qemu-efi-aarch64_2025.02-8+deb13u1_all.deb) | `AAVMF_CODE.secboot.fd`、`AAVMF_VARS.ms.fd` | `a00b2411a79c8aeafd95a7c868ac3cd1aab592f1af9fff965f02d81a625276ed` |
| AMD64 | [ovmf 2025.02-8+deb13u1](https://deb.debian.org/debian/pool/main/e/edk2/ovmf_2025.02-8+deb13u1_all.deb) | `OVMF_CODE_4M.secboot.fd`、`OVMF_VARS_4M.ms.fd` | `78e0d54df11fc77406cb7a0bc9a39e5bca6d1cbe06556b91d9a73491c52decdf` |

这两个固定摘要来自经 Debian 归档和发行密钥验证的 `trixie/InRelease` 与对应 Packages 索引。软件包的 `.ms.fd` 代码文件是指向相应 `.secboot.fd` 的符号链接，程序直接读取其目标。预登记的微软证书为该发行版提供的 2011 系列。请勿假设其他版本或未来更新的安装盘仍由同一证书链签名。若固件报告签名不可信，请停止并核对介质和受支持的签名数据库。

默认目录为 `~/.local/share/meadowvm/firmware/<架构>/debian-2025.02-8-deb13u1`。可用 `MEADOWVM_SECURE_FIRMWARE_DIR` 指定本用户独占的绝对路径，目录内仍按发行版本分开。可在联网机器准备后将整个同架构版本目录复制到离线宿主，目录权限为 0700、文件为 0600，启动前仍会核对全部摘要。包括 `MEADOWVM_FIRMWARE` 和 `MEADOWVM_VARS` 在内的普通固件设置不会替换此安全启动模板。

ARM64 的 QEMU virt 使用两块各 64 MiB 的 pflash。变量模板只在首次启动时复制，已有状态不会被新模板覆盖。请勿单独移动、删除或重置系统盘、UEFI 变量或 TPM 状态。启用磁盘加密前应妥善保存恢复密钥。当前 Windows 实例不支持单盘快照、整机备份或额外数据云盘。

## 微软原版介质

2026 年 12 月 17 日，使用[微软 Windows 11 Arm64 下载页](https://www.microsoft.com/en-us/software-download/windows11arm64)选择多版本 ARM64 镜像和简体中文。以下校验值仅对应当时的具体版本，下载其他版本请以官网当前表格为准。

| 项目 | 值 |
| --- | --- |
| 版本 | Windows 11 ARM 64 26H2 26300.9457，简体中文 |
| 文件名 | `Windows11_Client_arm64_zh-cn_26300_9457.iso` |
| 大小 | 8,852,006,912 字节 |
| SHA-256 | `cd573df724862300895d0f5d0836e663756d22cc4e964c752efdc05b4fc09e8b`，与官网核对一致 |

## 安全启动实测

以下使用全新临时实例和只读正版 ISO。Apple Silicon 上的 QEMU 11.1.3 采用 HVF、`virt-9.2` 兼容机型及默认中断控制器。默认 `virt` 和强制指定 `virt-9.2,gic-version=3` 均曾停在固件画面，不能据此认定客户机启动完成。

| 场景 | 结果 |
| --- | --- |
| ARM64 Windows 11，HVF | 第 7 秒按键引导，约 20 秒进入中文安装程序。在 WinPE 只读查询 `UEFISecureBootEnabled`，结果为 `REG_DWORD 0x1`。 |
| ARM64 Windows 11，TCG | 约 90–130 秒出现语言页。相同的只读查询返回 `0x1`。 |
| ARM64 Debian 13，HVF / TCG | SSH 实读 `SecureBoot=1`、`SetupMode=0`，PK、KEK、db 变量均非空。单次首次登录分别约 12.2 秒和 38.9 秒。 |
| AMD64 Debian 13，TCG | 微软预登记 OVMF 4M 模板。约 47.1 秒后 SSH 回读 `SecureBoot=1`、`SetupMode=0`，PK、KEK、db 均非空。 |

若要在 WinPE 核实实际状态，可在全新实例的语言页按 Shift+F10，确认进入 `X:\sources` 提示符后只读查询。结果 `0x1` 表示本次启动中 Windows 识别到安全启动已启用。该查询不会改变配置。

```bat
reg query HKLM\SYSTEM\CurrentControlSet\Control\SecureBoot\State /v UEFISecureBootEnabled
```

验证没有越过许可、密钥或磁盘确认页，也未安装或激活 Windows。安全启动已启用不能替代完整系统安装、驱动、反作弊或应用兼容性测试。这里使用标准虚拟 pflash 变量存储，不承诺能抵抗宿主机管理员或获得写入固件文件权限的攻击者。

## WinPE 首屏实测

同日，在 Apple Silicon 上使用 QEMU 11.1.3、HVF、swtpm 0.10.2，创建了 2 核、4096 MiB 内存和 64 GiB 独立 NVMe 系统盘的临时实例。上面的官方镜像只读挂载，未载入应答文件。只验证引导和第一屏交互。

| 启动后 | 观察结果 |
| --- | --- |
| 4 秒 | 仍在 TianoCore 固件页。第一次尝试在这里按键过早，错过光盘提示后进入了 UEFI Shell。 |
| 7 秒 | 重新创建干净实例后，看到光盘启动提示，通过私有 VNC 发送一个普通字母键。 |
| 20 秒 | 800×600 画面显示「Windows 11 安装程序」和「选择语言设置」，语言为简体中文（中国大陆）。 |
| 40 秒 | 在首屏移动鼠标并只按一次 Tab。指针出现在指定位置，焦点框切换到语言选项，仍停留在同一页。随后终止临时实例并回收磁盘和 TPM 进程。 |

这次验证确认安装介质引导链、基本画面和 USB 键鼠可用。没有点「下一步」，没有接受许可、安装系统或激活。未进入磁盘选择页，不能据此确认 Windows 能识别 NVMe、网卡或正常完成安装。

### 可选的开发者复验

在仓库根目录执行。仅使用已经核对过的原版交互式 ISO。下面的校验值仅适用于表中的简体中文 ARM64 版本。

```sh
MEADOWVM_WINDOWS_SECURE=1 \
MEADOWVM_WINDOWS_TEST_ISO="/absolute/path/to/Windows11_Client_arm64_zh-cn_26300_9457.iso" \
MEADOWVM_WINDOWS_TEST_SHA256=cd573df724862300895d0f5d0836e663756d22cc4e964c752efdc05b4fc09e8b \
go test -count=1 -v -run '^TestWindowsPEBoot$' ./internal/vm
```

先在相同运行用户下准备安全启动固件。测试会重新计算完整摘要，创建独立测试机，并在约第 7 秒发送一个字母键尝试从光盘引导。不同主机的启动延迟可能不同。测试在 `internal/vm/.local/winpe-*` 留存帧图。仅在人工确认本轮已到达语言选择页后，才可在该次输出目录新建空文件 `request-tab`，触发一次焦点移动并生成 `focus.png`。应比较前后两张图并确认仍停在首屏。若无人确认则只记录画面，不计为 Windows 安装成功。

也可在复验命令中加入 `MEADOWVM_WINPE_INSPECT=1`，使用可选的人工诊断模式。先确认语言选择页可见，再在本轮私有输出目录中创建空文件 `inspect`，触发 Shift+F10。核对 `diagnostic.png` 中的 WinPE 命令提示符后，再创建 `type-query` 以输入上面的固定查询。核对 `check-command.png` 中完整的只读命令后，最后创建 `read-value`。请人工核对 `registry.png` 中的实际值。每个标记仅适用于这次临时测试，不会自动点击安装器。

如需重复 Linux 变量核验，设置 `MEADOWVM_SECURE_TEST_IMAGES` 指向含当前架构可信 Debian 13 genericcloud 镜像的目录，再运行 `go test -count=1 -v -run '^TestSecureGuest$' ./internal/vm`。测试生成独立差量盘和临时 SSH 公钥，只读查询来宾 efivarfs 并回收。变量文件头四个字节为属性，实际状态从偏移量 4 读取。

## 其他实测和限制

- 在 Apple Silicon、QEMU 11.1.3、swtpm 0.10.2 上，用独立的空白临时系统盘完成了 HVF 与 TCG 设备启动、TPM 识别、UEFI 和 TPM 状态留存、管理进程退出后接管及关机测试。ARM64 的 Windows 硬件配置通过 RFB 3.8 读取到 800×600 固件画面。QMP 确认安装盘和数据光盘均只读。
- Apple Silicon 使用 16 KiB 主机页时，QEMU 11.1.3 的 HVF 会拒绝映射可选 TPM 物理确认接口（PPI）的较小内存区域。在这一平台关闭该附加接口，仍保留 TPM 2.0 设备及状态。依赖该接口的固件确认操作可能不可用。
- 依赖检查仅表明本机存在所需程序和固件文件。它不检验 CPU 是否列入微软兼容清单、Secure Boot 密钥是否已登记，或网卡、显卡及其他设备是否被特定 Windows 版本识别。ramfb 与 VGA 不提供 GPU 直通，未验证 DirectX 12、WDDM 2.0、3D 加速或游戏性能。
- 在同一台 Mac 上使用 amd64 测试程序和 x86_64 TCG 另验空盘配置。Q35、VGA 1280×800、UEFI、TPM 设备均能启动和重连。未用 x64 Windows 安装介质实测。
- 另用 Alpine 3.25.1 ARM64 标准 ISO 验证了只读 USB 启动、1280×800 virtio-gpu 图形登录界面、键盘输入与截图。Linux 通过不能替代 Windows 安装验证。

请核对[微软 Windows 11 系统要求](https://www.microsoft.com/zh-cn/windows/windows-11-specifications)、[Windows 11 Arm ISO 说明](https://learn.microsoft.com/zh-cn/windows/arm/iso)和 [QEMU TPM 设备文档](https://www.qemu.org/docs/master/specs/tpm.html)。
