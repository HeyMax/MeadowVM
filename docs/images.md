# 镜像、离线部署与版本升级

MeadowVM默认使用 [Alpine Linux 官方云镜像](https://alpinelinux.org/cloud/) 的 generic cloud-init 虚拟机版，也提供 [Debian 13 genericcloud](https://cloud.debian.org/images/cloud/trixie/20260712-2537/)。用户创建首台主机时会自动下载当前架构对应的 QCOW2。后续主机共享只读基础镜像，各自的写入保存在独立差量盘里。系统盘、快照仍然依赖原始基础镜像，请勿移动或原地替换它。

## 预置镜像

| 镜像 | ID | SSH 用户 | 管理员命令 | 最小系统盘 |
| --- | --- | --- | --- | ---: |
| Alpine 3.25.1 | `alpine-3.25.1` | `alpine` | `doas` | 2 GiB |
| Debian 13 | `debian-13-20260712-2537` | `debian` | `sudo` | 3 GiB |

基础镜像中不含用户密钥。每台虚拟机的 Ed25519 公钥和主机名由只读 `CIDATA` 盘通过 [cloud-init NoCloud](https://docs.cloud-init.io/en/latest/reference/datasources/nocloud.html) 交付，私钥保留在宿主机。SSH 只允许公钥登录，禁用 root 远程登录。

| 宿主架构 | 官方下载 | 缓存文件名 | 下载字节数 |
| --- | --- | --- | ---: |
| Apple Silicon / ARM64 | [Alpine aarch64 QCOW2](https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/alpine-3.25.1-aarch64-cloudinit-r0.qcow2) | `alpine-3.25.1-arm64.qcow2` | 217579520 |
| x86-64 | [Alpine x86_64 QCOW2](https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/alpine-3.25.1-x86_64-cloudinit-r0.qcow2) | `alpine-3.25.1-amd64.qcow2` | 172359680 |
| Apple Silicon / ARM64 | [Debian arm64 QCOW2](https://cloud.debian.org/images/cloud/trixie/20260712-2537/debian-13-genericcloud-arm64-20260712-2537.qcow2) | `debian-13-20260712-2537-arm64.qcow2` | 335413248 |
| x86-64 | [Debian amd64 QCOW2](https://cloud.debian.org/images/cloud/trixie/20260712-2537/debian-13-genericcloud-amd64-20260712-2537.qcow2) | `debian-13-20260712-2537-amd64.qcow2` | 340393984 |

## 兼容性边界

- 两个发行版均使用固定构建号。当前 Debian 云镜像内的版本是 13.6，启动时不会自动更新软件包。按实际需要为客机配置受控网络和安全更新。
- 在 Apple Silicon 上用 QEMU 11.1.3 的 TCG 仿真 x86-64 时，默认 Q35 配置会让此 Debian 镜像卡在 GRUB。x86-64 的 TCG 路径使用 `q35,smm=off`，不会向来宾提供系统管理模式。KVM 与 ARM64 的虚拟机配置不变。TCG 仿真结果不能证明物理机 KVM 的性能或兼容性。
- 目录根据宿主 CPU 架构选择镜像。Apple Silicon 上的 x86-64 验证通过专用测试命令完成，控制台默认提供原生 ARM64 系统。

## 在离线主机上导入

下面的步骤只预置云主机镜像。离线主机仍需提前备好MeadowVM、QEMU、OpenSSH 和所属架构的固件。

1. 在联网电脑上下载目标架构的官方镜像，按表中缓存文件名命名。把文件带到目标电脑，在文件所在目录执行后续命令。
2. 首次部署时，在启动MeadowVM前导入。已运行的环境先退出控制面，确保没有任何下载任务。若同名基础盘已经存在，脚本会停止，避免损坏依赖它的实例。
3. 核对 SHA-256 后复制到 `$MEADOWVM_HOME/images`。默认数据目录为 `~/.meadowvm`。如果之前设置过 `MEADOWVM_HOME`，请保持一致。以下命令默认导入 Alpine。要导入 Debian，请先将脚本里的 `family=alpine` 改成 `family=debian`。

```sh
(
    set -eu
    umask 077
    family=alpine
    case "$family/$(uname -m)" in
      alpine/arm64|alpine/aarch64)
        file=alpine-3.25.1-arm64.qcow2
        checksum=14f19b593d903232e40f874d28fe63b4f32b726f1ac9ac92887b97c94b00e612 ;;
      alpine/x86_64|alpine/amd64)
        file=alpine-3.25.1-amd64.qcow2
        checksum=d4b629ff291d20b96d4d8a2bd136bdd355faee3e48fe4352926f68c2a8503c58 ;;
      debian/arm64|debian/aarch64)
        file=debian-13-20260712-2537-arm64.qcow2
        checksum=a3aa455be91fb458a20fad5db4f4c814f7e86d985cea360a28ad64054c3f0bab ;;
      debian/x86_64|debian/amd64)
        file=debian-13-20260712-2537-amd64.qcow2
        checksum=2cab162ddebb1ef083cca8f8261f77c93ae70f98252aabfeb1d8a28c30b191b1 ;;
      *) echo '当前架构尚未纳入镜像目录' >&2; exit 1 ;;
    esac
    verify() {
        if command -v sha256sum >/dev/null; then
            printf '%s  %s\n' "$checksum" "$1" | sha256sum -c -
        else
            printf '%s  %s\n' "$checksum" "$1" | shasum -a 256 -c -
        fi
    }
    verify "$file"
    dir="${MEADOWVM_HOME:-$HOME/.meadowvm}/images"
    mkdir -p "$dir"
    tmp=$(mktemp "$dir/.import-XXXXXXXX")
    trap 'rm -f "$tmp"' EXIT
    cp "$file" "$tmp"
    verify "$tmp"
    chmod 0444 "$tmp"
    ln "$tmp" "$dir/$file"
)
```

导入成功后执行 `meadowvm up`，通过 `meadowvm status` 确认镜像状态为 `ready`。启动时会重新检查已有文件的长度和 SHA-256。校验失败会尝试重新下载。离线时若显示下载失败，请核对目录、文件名和校验结果。

## 升级与贡献

- Debian 选择 [固定版本目录](https://cloud.debian.org/images/cloud/trixie/) 中的 `genericcloud` 版本，对照[官方 SHA-512 清单](https://cloud.debian.org/images/cloud/trixie/20260712-2537/SHA512SUMS)核验两个架构的下载。避免使用随时间变化的 `latest` 地址。
- 在 [Alpine 版本目录](https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/cloud/) 选定固定版本和修订号。确认目标文件为 VM 的 cloud-init 版，支持 NoCloud。对照同名 `.yaml` 的架构、引导方式及大小。
- 根据同名 `.qcow2.sha512` 文件比对官方 SHA-512。更新信任基准时应使用独立获取并核对指纹的 Alpine 发布密钥验证同名 `.asc` 签名。然后计算本地 SHA-256 和精确的下载字节数。生产下载器只使用源码内固定的 SHA-256 和大小，不在运行时信任远端清单。
- 在 [镜像目录实现](../internal/images/images.go) 中使用全新的镜像 ID 和文件名。新镜像可排到第一位，但仍需保留旧版本条目，避免现有实例失去基础镜像。已有实例如需升级，创建新主机并迁移数据。不要改变原差量盘的基础文件。
- 贡献新发行版时，单独核对登录名、管理员组、提权工具、SSH 配置和网卡初始化。Alpine 使用 `wheel` 和 `doas`，Debian 使用 `sudo` 组和 Bash。两个镜像均不要求开机联网安装软件。每个架构都要实测启动、登录、文件系统扩容、关机和重启。
- 在仓库根目录执行 `go test -race ./internal/images`。已预置 amd64 镜像并安装 `qemu-system-x86_64` 时，可在 macOS 或 Linux 上运行下面的 BIOS 集成测试。它使用 TCG、临时差量盘、仅绑定回环地址的 SSH 转发和一次性测试密钥。

```sh
MEADOWVM_BIOS_IMAGE_DIR="${MEADOWVM_HOME:-$HOME/.meadowvm}/images" \
  go test -count=1 -v -run '^TestBIOSSeed$' ./internal/images
```

验证 Debian 时，设置 `MEADOWVM_DEBIAN_IMAGE_DIR` 指向 Debian 缓存目录，运行 `go test -count=1 -v -run '^TestDebianSeed$' ./internal/images`。默认按宿主机架构测试，目前覆盖 Apple Silicon 的 HVF 和 x86-64 的 TCG。在 Apple Silicon 上也能通过 `MEADOWVM_DEBIAN_ARCH=amd64` 测试 x86-64 镜像。

这些测试会检查 NoCloud 初始化、根分区扩容、SSH 公钥登录、管理员权限和 ACPI 关机。在联网环境可另行运行 `MEADOWVM_TEST_DOWNLOAD=1 go test -count=1 -v -run '^TestOfficialDownload$' ./internal/images`，验证宿主机架构的真实下载与校验链路。该命令会重新下载整张镜像到测试临时目录。

请勿将下载的镜像、私钥、种子盘或实例数据提交至仓库。
