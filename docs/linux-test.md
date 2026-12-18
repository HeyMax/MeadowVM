# Linux ARM64 真机验收

> 以下记录来自更名前的 0.1 控制面，示例已换成新命令名。0.2 的图形桌面与 Windows 测试在独立记录中说明，未对新版本的每种组合重复认证。

## 实测范围

2026-12-16，MeadowVM `0.1.0-dev`。在 Apple Silicon 上，用 Lima 2.2.0 的 VZ 驱动单独运行 Debian 13 ARM64。MeadowVM 控制面、QEMU 和 OpenSSH 客户端均在 Debian 内运行。控制面分别通过 KVM 和 TCG 启动了独立的 Alpine 客户机。两轮使用同一份开发版二进制，SHA-256 为 `0cc62e9175f1481d332c8597235aa2e9303875c12422aa8c4d4bf6f21605b69f`。后续构建需单独复验。

| 层级 | 实测配置 |
| --- | --- |
| Linux 宿主 | Debian 13，内核 `6.12.95+deb13-cloud-arm64`，2 vCPU，3 GiB 内存，10 GiB 虚拟盘 |
| 虚拟化 | QEMU 10.0.13，`/dev/kvm` 可用，`meadowvm doctor` 及 `status` 在两轮分别回读到 `kvm` 和 `tcg` |
| 内层客户机 | Alpine 3.25.1 aarch64，内核 `7.3.9-0-virt`，1 vCPU，768 MiB 内存，3 GiB 磁盘 |
| 网络 | 控制台及内层 SSH 只监听 IPv4 回环。客户机使用隔离网络。 |
| 结果 | SSH 登录、重启控制面后同一实例重新接管、正常关机、删除、停止服务，两个模式均通过。 |

| 控制面模式 | 实例 ID | 首次轮询到 `ready=true` | SSH 回环端口 |
| --- | --- | ---: | ---: |
| KVM | `v-3e20388a9f3e` | 30 秒 | 40359 |
| TCG | `v-23b690238d98` | 53 秒 | 33249 |

两轮均预置了只读镜像，每 2 秒轮询一次。启动时间是单次观测值，不包含首次下载耗时。下方是 KVM 轮次的节选，端口和实例 ID 每次都会变化。

```text
v-3e20388a9f3e  linux-check  creating  SSH:40359 ready=false
v-3e20388a9f3e  linux-check  running   SSH:40359 ready=true
linux-check
Linux linux-check 7.3.9-0-virt #1-Alpine SMP PREEMPT_DYNAMIC 2026-12-15 07:12:22 aarch64 Linux
alpine
3.25.1
/dev/vda2  2.6G  129.5M  2.4G  5% /
127.0.0.1:40359  qemu-system-aar
127.0.0.1:17932  meadowvm
v-3e20388a9f3e  linux-check  running   SSH:40359 ready=true
linux-check
aarch64
v-3e20388a9f3e  linux-check  stopped   SSH:40359 ready=false
PASS: linux bootstrap, real SSH, manager restart, graceful stop and cleanup
```

## 在独立 Debian 宿主上复现

在空闲的 ARM64 Debian 13 机器上按下述步骤操作。可复用一台专门的测试虚拟机，在外层允许嵌套虚拟化。实测外层使用 [Debian 13 genericcloud ARM64 官方镜像](https://cloud.debian.org/images/cloud/trixie/20260712-2537/debian-13-genericcloud-arm64-20260712-2537.qcow2)，SHA-512 为 `8543d795f2fde630eb66c492f245a8c1da19dedc636e0a8e7b3d0f95920e1a05aa911ef2d82d177d41cc53ced5fccbd2a3945d07fa5e15018914c4d864bb07ed`。外层设置 `vmType: vz`、`nestedVirtualization: true`、`plain: true`、`mounts: []`，禁用 SSH agent 转发和用户端口转发。通过独立的 `LIMA_HOME` 创建测试机，文件由 SCP 传入。

在源码目录交叉构建。将生成的二进制和[经校验的官方 ARM64 Alpine 镜像](images.md)复制到这台测试宿主的 `/tmp`。

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o meadowvm ./cmd/meadowvm
```

在测试宿主安装依赖。仅在这台专用系统中启用测试用户的 KVM 权限，变更用户组后重新登录。若没有 `/dev/kvm`，可使用 TCG 验证软件模拟。

```sh
sudo apt-get update
sudo apt-get install -y --no-install-recommends qemu-system-arm qemu-utils qemu-efi-aarch64 openssh-client
if test -c /dev/kvm; then sudo usermod -aG kvm "$(id -un)"; fi
```

以下命令以普通用户执行，用新的数据目录隔离本次验收。验证 KVM 时先执行 `export MEADOWVM_ACCEL=kvm`，验证纯软件模拟时先执行 `export MEADOWVM_ACCEL=tcg`。每次切换模式前先结束上一轮服务和实例。在同一个 shell 内完成。当前控制台默认使用 17942 端口，若已占用，可先设置 `MEADOWVM_PORT=0` 由系统分配空闲端口。

```sh
set -eu
umask 077
MEADOWVM_HOME="$(mktemp -d "$HOME/meadowvm-test.XXXXXXXX")"
export MEADOWVM_HOME MEADOWVM_NO_BROWSER=1
install -d -m 700 "$MEADOWVM_HOME/images" "$MEADOWVM_HOME/bin"
export PATH="$MEADOWVM_HOME/bin:$PATH"
install -m 755 /tmp/meadowvm "$MEADOWVM_HOME/bin/meadowvm"
install -m 400 /tmp/alpine-3.25.1-arm64.qcow2 "$MEADOWVM_HOME/images/"
(cd "$MEADOWVM_HOME/images" && echo '14f19b593d903232e40f874d28fe63b4f32b726f1ac9ac92887b97c94b00e612  alpine-3.25.1-arm64.qcow2' | sha256sum -c -)
meadowvm doctor
meadowvm up >/dev/null
meadowvm create linux-check 1 768 3 --network isolated

wait_for_state() {
    for attempt in $(seq 1 150); do
        state=$(meadowvm ls | grep 'linux-check' || true)
        case "$state" in
            *"$1"*) echo "$state"; return 0 ;;
            *error*) echo "$state"; return 1 ;;
        esac
        sleep 2
    done
    meadowvm log linux-check | tail -20
    return 1
}

wait_for_state ready=true
meadowvm ssh linux-check 'hostname; uname -a; id -un; cat /etc/alpine-release; df -h /'
ss -ntlp | grep -E 'meadowvm|qemu'
meadowvm down
sleep 2
meadowvm up >/dev/null
wait_for_state ready=true
meadowvm ssh linux-check 'hostname; uname -m'
meadowvm stop linux-check
wait_for_state stopped
meadowvm rm linux-check --yes
test -z "$(ls -A "$MEADOWVM_HOME/vms")"
meadowvm down
sleep 2
test ! -e "$MEADOWVM_HOME/control.sock"
```

验收后只清理自己创建的临时目录和外层测试机。若中途退出，应使用相同的 `MEADOWVM_HOME` 先确认客户机状态，正常停止并回收。

## 驱动复测

额外执行 `TestAlpineGuest`，确认第 1 块独立数据盘在来宾中可读到序列号 `d-example`，两条不同的回环端口均成功通过公钥登录同一台客户机，且 QMP 正常关机后回读实例已停止。结果如下。

| 模式 | 默认 / 额外 SSH 映射 | 首次 SSH 登录耗时 | 完整测试耗时 |
| --- | --- | ---: | ---: |
| KVM | 44103 / 38465 | 28.271 秒 | 34.16 秒 |
| TCG | 45373 / 37277 | 49.171 秒 | 63.58 秒 |

在具有 Go 工具链的 Linux 宿主上，以下测试可以分别验证 KVM 和强制软件模拟两条路径。测试使用临时密钥和数据目录，不需要外网，镜像必须已经存在。也可在开发机用 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o check-linux ./internal/vm` 交叉编译后传入测试宿主，按相同环境变量运行 `./check-linux -test.v -test.run '^TestAlpineGuest$'`。

```sh
export MEADOWVM_VM_IMAGE_DIR="$MEADOWVM_HOME/images"
MEADOWVM_ACCEL=kvm go test -count=1 -v -run '^TestAlpineGuest$' ./internal/vm
MEADOWVM_ACCEL=tcg go test -count=1 -v -run '^TestAlpineGuest$' ./internal/vm
```

## 失败判定

- `running` 只说明虚拟化进程存活。必须看到 `ready=true`，并通过 SSH 回读主机名和系统信息。
- KVM 要求外层虚拟化支持、Linux 内核支持和当前用户拥有设备读写权限。若 `doctor` 显示 `tcg`，只计软件模拟通过。若设备存在但 QEMU 报 KVM 初始化失败，请检查嵌套虚拟化设置，或在启动服务前设置 `MEADOWVM_ACCEL=tcg` 重新验证。
- 找不到引导固件时先核对 `qemu-efi-aarch64`，实测使用 `/usr/share/qemu-efi-aarch64/QEMU_EFI.fd`。遇到启动超时先保留 `meadowvm log linux-check` 及相应实例目录中的 `qemu.log`。
- 本次 Linux 控制面证据针对 ARM64。没有用这次结果推断 Linux x86_64 宿主或其他发行版的兼容性。
