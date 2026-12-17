# 镜像选择与维护

打开「镜像库」，选择当前宿主机架构对应的系统。轻量服务优先选 Alpine，习惯 apt 的用户可以选 Debian 或 Ubuntu。一键 Linux 图形桌面目前使用 Alpine。其他镜像提供 SSH 环境，图形设备选项本身不会替客机安装桌面。

## 内置目录

每个 ID 在 ARM64 和 x86-64 上各对应一个固定构建。表中的内存和磁盘为 MeadowVM 的创建下限。实际部署需要为应用留出余量。官方地址、完整 SHA-256、下载字节数、QCOW2 虚拟容量、发布时间及上游校验单见[机器可读目录](../internal/images/catalog.json)。`published` 按上游文件的 Last-Modified 日期记录，可能与构建号相差一两天。

| 系统与官方来源 | ID | 登录名 | 内存 MiB / 系统盘 GiB | ARM64 | x86-64 |
| --- | --- | --- | ---: | --- | --- |
| [Alpine 3.25.1](https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/) | `alpine-3.25.1` | alpine | 512 / 2 | 实测 | 实测 |
| [Debian 13](https://cloud.debian.org/images/cloud/trixie/20260712-2537/) | `debian-13-20260712-2537` | debian | 512 / 3 | 实测 | 实测 |
| [Ubuntu 24.04 LTS](https://cloud-images.ubuntu.com/releases/noble/release-20261213/) | `ubuntu-24.04-20261213` | ubuntu | 1024 / 4 | 实测 | 实测 |
| [Ubuntu 26.04 LTS](https://cloud-images.ubuntu.com/releases/resolute/release-20261212/) | `ubuntu-26.04-20261212` | ubuntu | 1024 / 4 | 实测 | 实测 |
| [Fedora Cloud 45](https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/) | `fedora-45-1.4` | fedora | 2048 / 5 | 实测 | 实测 |
| [Rocky Linux 9.9](https://dl.rockylinux.org/pub/rocky/9/images/) | `rocky-9.9-20261112.0` | rocky | 1024 / 10 | 实测 | 实测 |
| [AlmaLinux 9.9](https://repo.almalinux.org/almalinux/9/cloud/) | `almalinux-9.9-20261130` | almalinux | 1024 / 10 | 实测 | 实测 |
| [openSUSE Leap 16.0](https://download.opensuse.org/distribution/leap/16.0/appliances/) | `opensuse-16.0-18.123` | opensuse | 2048 / 2 | 实测 | 实测 |

- **实测**（`tested`）代表该架构和版本的镜像曾成功启动并通过 SSH 公钥登录、管理员命令和正常关机。ARM64 测试使用 Apple Silicon 和 HVF，x86-64 测试使用 QEMU 的 TCG 软件仿真。这些结果不代表已经验证物理机 KVM 或上述每一个内存下限。
- **预览**（`preview`）代表已核对官方校验单、下载字节数、QCOW2 文件头和虚拟盘容量。尚未在该组合上实测开机和 SSH，不能据此认定可用于生产。尚未下载整包时，清单检查不等于整盘内容校验。
- **旧版**（`legacy`）用于保留既有实例的镜像引用。不要用新版本文件替换同一 ID 的旧文件。

## 客机兼容性记录

2026-12-17 在 Apple Silicon 上用隔离网络、HVF 和 UEFI 验证了以下 ARM64 构建。每次启动都使用独立的临时差量盘和新 SSH 密钥。验证包括登录名、主机名、`sudo -n id -u`、根分区、`cloud-init status --wait --long`、sshd 公钥认证策略和 QMP 正常关机。表中根分区为 `df -h /` 的实测值，文件系统、引导分区和保留空间会占用部分系统盘容量。

| ARM64 系统 | 测试内存 / 系统盘 | 根分区 | 结果 |
| --- | --- | --- | --- |
| Ubuntu 24.04.5 LTS | 1024 MiB / 4 GiB | 2.9G | 通过 |
| Ubuntu 26.04.1 LTS | 1024 MiB / 4 GiB | 2.9G | 通过，隔离模式首启较慢 |
| Fedora Cloud 45 | 2048 MiB / 5 GiB | 5.0G | 修正主机名初始化后通过 |
| Rocky Linux 9.9 | 1024 MiB / 10 GiB | 8.9G | 通过 |
| AlmaLinux 9.9 | 1024 MiB / 10 GiB | 8.8G | 通过 |
| openSUSE Leap 16.0 | 2048 MiB / 3 GiB | 2.5G | 通过，未实测 2 GiB 最小盘 |

Ubuntu 26.04 在默认隔离模式下等待网络就绪约两分钟，整轮测试耗时 140.66 秒，随后 cloud-init 成功结束。建议为首次启动留出 240 秒。最小系统盘测试后根分区仅余约 654 MiB，需要安装软件时建议至少分配 8 GiB。

Fedora 45 首次测试时，cloud-init 在启动早期调用 `hostnamectl`，因系统总线尚未就绪而报告 `degraded done`。新版仅在 Fedora 种子盘中改用首次启动命令设置运行时主机名，并写入 `/etc/hostname`。新实例复测返回 `extended_status: done`，未出现可恢复错误。此改动不会重置已有实例。

Rocky Linux 与 AlmaLinux 测试时，宿主机 OpenSSH 提醒本次连接未协商抗量子密钥交换。公钥认证仍可用。若环境要求抗量子密钥交换，请先更新客机 OpenSSH 并重新验证协商结果。

### x86-64 软件模拟验证

以下记录来自 2026-12-17 的 Apple Silicon 宿主，使用 QEMU x86-64 TCG、q35 和隔离网络。时间从启动测试到确认正常关机，包含初始化和 SSH 登录，不含镜像下载。每项均以完整原始文件校验、主机名、登录、提权、cloud-init 正常结束和 SSH 配置核对通过为准。Alpine 与 Debian 的 x86-64 基线另见[前期验证](verification.md)。

| 构建 | 登录用户 | 单次测试耗时 |
| --- | --- | ---: |
| Ubuntu 24.04 LTS | ubuntu | 99.42 秒 |
| Ubuntu 26.04 LTS | ubuntu | 190.49 秒 |
| Fedora Cloud 45 | fedora | 68.44 秒 |
| Rocky Linux 9.9 | rocky | 67.65 秒 |
| AlmaLinux 9.9 | almalinux | 57.22 秒 |
| openSUSE Leap 16.0 | opensuse | 93.87 秒 |

## 创建和访问

```sh
meadowvm up
meadowvm images
meadowvm create demo 2 2048 12 --image ubuntu-24.04-20261213
meadowvm wait demo 180
meadowvm ssh demo
```

首次创建时按需下载基础镜像。Ubuntu 的官方下载文件以 `.img` 结尾，实际内容是 QCOW2。MeadowVM 在使用前核对字节数和固定 SHA-256。每台虚拟机生成单独的 Ed25519 密钥，通过只读 [NoCloud](https://docs.cloud-init.io/en/latest/reference/datasources/nocloud.html) 种子盘交付公钥和主机名。SSH 私钥留在本机，默认禁用 root 远程登录和口令认证。Alpine 管理员命令使用 `doas`，其余模板配置 `sudo`。

默认隔离模式下，种子盘不请求在线安装和升级。请按需为客机配置受控网络和系统安全更新。x86-64 TCG 使用 `q35,smm=off`，防止 Debian 在该仿真组合下卡在 GRUB。此参数不改变 ARM64 和 KVM 的机器配置。

## 预下载、离线导入和缓存回收

1. 目标机器需提前安装 MeadowVM、QEMU、OpenSSH 及对应固件。联网机器从[目录](../internal/images/catalog.json)中查找目标 `id` 和 `arch`，下载对应 `url` 的原始文件。不要解压、转换或重打包。
2. 在目标机打开镜像的「版本与维护」，点「导入本地文件」。导入时会验证完整文件长度与 SHA-256。如果同一版本已存在，导入不会覆盖它。若云镜像的官方链接已经失效，可从自己的可信归档中找回**完全相同**的构建。
3. 点击「重新校验」可以检查已有文件。缓存目录默认为 `~/.meadowvm/images`，自定义时为 `$MEADOWVM_HOME/images`。缓存文件名是 `<id>-<arch>.qcow2`。多个实例共享一份只读基础镜像，所有更改位于各自的差量盘内。即使主机已关机，差量系统盘及其快照仍可能引用基础文件。
4. 只有未被引用的缓存才能通过「移除缓存」清除。请勿手动删除、移动或覆盖有依赖的基础文件。升级发行版时，先准备新主机并迁移数据，验证完成后再处理旧主机。

### 从命令行维护单个版本

先用 `meadowvm images` 查看本机可用 ID。下载和复核会等待最终结果，不会把已排队当作完成。离线导入使用原文件路径，仅对缺少的缓存生效。移除缓存需要 `--yes`，有依赖时仍会拒绝。

```sh
meadowvm image download ubuntu-24.04-20261213
meadowvm image verify ubuntu-24.04-20261213
# 在另一台缺少该镜像的同架构宿主机上
meadowvm image import ubuntu-24.04-20261213 ./ubuntu.img
# 仅在不再需要缓存时
meadowvm image remove ubuntu-24.04-20261213 --yes
```

## 维护清单

仓库中的 GitHub Actions 工作流 `Check official image catalog` 每周二 UTC 04:27、相关文件推送后或手动触发时检查官方索引。拉取请求只做离线校验。任务仅有读取权限，摘要列出失效项和待审核的更新候选。它不会更新用户设备，也不会自动替换镜像、改写清单或创建发布。维护者核对签名并实测新版本后，再随新版发布。


[检查脚本](../scripts/check-catalog.py)使用 Python 3 标准库，不启动管理服务，不改写目录，也不替用户接受新版本。以下命令在源码仓库根目录执行。

```sh
# 仅检查内置目录的字段、URL、版本与容量
python3 scripts/check-catalog.py --offline

# 只检查已固定文件的官方校验单、长度和文件头，上游更新索引中断时可单独运行
python3 scripts/check-catalog.py --pins-only

# 读取各自的官方校验单、前 256 字节及更新索引
python3 scripts/check-catalog.py

# 同时校验指定的本地整包，文件缺失也视为失败
python3 scripts/check-catalog.py --offline --id ubuntu-24.04-20261213 --arch arm64 \
  --cache "${MEADOWVM_HOME:-$HOME/.meadowvm}/images" --require-cache

# 仅检查一个发行版，发现候选更新时提示 CI
python3 scripts/check-catalog.py --family debian --fail-on-update
```

默认检查成功返回 0，下载探测、清单、大小、格式或缓存校验失败返回 1。指定 `--fail-on-update` 且存在候选更新时返回 2。未指定 `--require-cache` 时跳过缺少的本地缓存。更新提示按当前受维护的系列或版本目录匹配，并不涵盖所有发行版的未来大版本。官方移除旧文件、限流、改变索引格式、代理不支持 Range 都可能导致探测失败，请查看失败项后逐个核实。Alpine 和 Debian 的官方清单为 SHA-512，目录对其另外固定已完整下载计算的 SHA-256。其余系列使用官方 SHA-256。自动检查不会代替发行签名验证。

新增或升级时，请使用官方的固定构建地址，按发行方说明独立核对发布密钥和清单签名。检查无外部 backing 文件、无加密、无外部数据文件的独立 QCOW2，并通过完整散列校验。为新构建使用新 ID，保留仍被依赖的老 ID，勿将 `latest` 指向可变文件。每个新架构默认标为预览，实测后再调整其状态。

## 复现客机测试

```sh
go test -race ./internal/images
MEADOWVM_GUEST_IMAGE_DIR="${MEADOWVM_HOME:-$HOME/.meadowvm}/images" \
  MEADOWVM_GUEST_IMAGE=ubuntu-24.04-20261213 MEADOWVM_GUEST_ARCH=arm64 \
  go test -count=1 -v -run '^TestCatalogGuest$' ./internal/images
```

需预先准备对应的完整缓存、QEMU 和 OpenSSH。该测试在临时目录创建独立差量盘，用仅绑定回环地址的 SSH 转发测试登录和关机。当前测试工具支持 Apple Silicon 的 ARM64 HVF 及 x86-64 TCG。请确认测试输出为 PASS，跳过测试不代表验收。另可用 `MEADOWVM_TEST_DOWNLOAD=1 go test -count=1 -v -run '^TestOfficialDownload$' ./internal/images` 重新验证默认 Alpine 镜像的完整下载与校验过程。
