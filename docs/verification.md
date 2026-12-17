# 单机预览版验收记录

以下为 2026-12-16 进行的 0.1 单机控制面基线验收，记录里的命令已换为新名称。0.2 增加图形和 AI 功能，详情见 [桌面与自动化](preview.md)。控制面为独立 Go 程序。重启、回滚和恢复的通过条件包括重新登录客户机核对真实数据。UI 测试的合成数据另行标注。

## 实测结果

| 检查 | 环境与结果 |
| --- | --- |
| Mac 完整生命周期 | Apple Silicon，macOS 26.4，QEMU 11.1.3，HVF。已缓存的 Alpine 3.25.1，1 核、768 MiB、3 GiB，从创建到首次实际 SSH 登录约 24.5 秒。客户机根分区 2.6 GiB，管理员命令回读 UID 0 |
| SSH 与初始化 | 实际读取 sshd 生效配置，禁止 root、密码和键盘交互，要求公钥。最终新实例 cloud-init 显示 done，errors 为空，recoverable_errors 为空 |
| 管理进程重启 | 客户机内先写 baseline，管理服务退出重开后同一实例仍在运行，重新登录读回 baseline |
| 数据盘 | 1 GiB 扩至 2 GiB，拒绝缩小。挂载后客机读取设备序列号和 4194304 个 512 字节扇区。运行时卸载、带盘删主机和删除挂载盘均被拒绝 |
| 冷快照 | 快照后写 changed，重启确认 changed。关机恢复快照，再启动读回 baseline，删除快照 |
| 离线改配 | vCPU 从 1 调为 2，内存从 768 调至 896 MiB。客机 nproc 返回 2，附加回环映射连到 SSH 服务。重复端口和运行中修改被拒绝 |
| 整盘恢复 | 拒绝覆盖现有实例。导出备份，删除原机，重启控制面，恢复独立系统盘后重新登录，读回 baseline。网络恢复隔离且附加映射为空。删除实例和备份后回查 |
| Linux ARM64 | 在独立 Debian 13 ARM64 虚拟化宿主内，KVM 与 TCG 分别约 30 秒和 53 秒到 SSH 就绪。两者都验证控制面重启、客机登录、额外 TCP 映射、正常关机和删除。见 [Linux 测试记录](linux-test.md) |
| Debian 13.6 双架构 | ARM64 HVF 约 13.49 秒、x86_64 TCG 约 41.78 秒，分别在临时磁盘上完成引导、初始化、SSH 登录、提权与正常关机。x86_64 TCG 使用 q35,smm=off，不改变 KVM 的默认值 |
| x86_64 客户机 | 在 Apple Silicon 上用 QEMU TCG 与 BIOS 启动 Alpine x86_64，完成 SSH、doas、根盘扩容、NoCloud 和 ACPI 关机。不能据此推断 Intel Mac 或 Linux x86_64 宿主已验收 |
| 浏览器实测 | 无头 Chromium 使用真实服务的一次性登录链接，点击新建、提交，等待串口和 SSH，就绪后登录核对主机名，切换明暗主题，正常关机，创建快照，删除实例，检查事件。浏览器无异常 |
| Debian 恢复 | 在真实控制台上创建 Debian 13.6 ARM64，SSH 登录、sudo、关机改配、NAT 确认拦截、独立云盘创建和挂卸载，生成系统盘备份后删除原机。还原开机后 SSH 读回 recovered，再逐一移除测试实例和备份 |
| 模拟接口 | 桌面、窄屏和手机布局，登录过期、表单冲突、快照、云盘、备份、NAT 风险提示等。详见 [Web 测试](../web/tests/README.md) |
| 负面测试 | 并发兑换同一票据仅一次成功。跨站来源、错误 Host、缺失 CSRF、越权登录、非法镜像、非私有数据目录、错误元数据、备份篡改、软硬链与同名覆盖被拒绝 |

数字为本次实验的单次记录，取决于硬件、缓存和镜像。测试机已有 QEMU。首次安装系统依赖、镜像下载耗时和宿主磁盘占用不包含在开机时间内。控制面依赖与镜像、虚拟机需分别计算。

## 复测方法

在仓库根目录执行。普通单测不要求联网，部分磁盘工具测试在缺少 QEMU 时会跳过。

```sh
go test -race -count=1 ./...
go vet ./...
go build -trimpath -ldflags='-s -w' -o .build/meadowvm ./cmd/meadowvm
```

真实集成测试使用项目内专属的 `.local` 数据目录，不要将它指向日常使用的控制面。先准备本机架构镜像，或让第一次创建自动下载。首次下载耗时过长时可先在测试控制台的镜像库完成下载。

```sh
export MEADOWVM_HOME="$PWD/.local"
export MEADOWVM_PORT=17933
mkdir -p "$MEADOWVM_HOME/images"
chmod 700 "$MEADOWVM_HOME" "$MEADOWVM_HOME/images"
python3 -u scripts/live-check.py
python3 -u scripts/browser-check.py
# 以下额外测试要求已有 Debian 镜像，测试目录不含实例、数据盘和备份
python3 -u scripts/browser-recovery.py
.build/meadowvm down
```

浏览器实测需已装 Python Playwright 和 Chromium。可用 `MEADOWVM_CHROMIUM` 选择本地浏览器可执行文件。脚本会创建真实的临时云主机、关停和重启专属测试管理服务，并删除本次测试创建的资源。失败时保留现场，请检查 `.local/events.jsonl`、串口和测试实例目录。截图仅保留在本地，不随源码分发。

## 已发现并修复

最初的 Alpine 用户配置让 OpenSSH 拒绝锁定的账号，直至检查客机日志才确认根因。已调整为不可匹配的密码哈希并强制仅公钥认证。Alpine 缺少可选的控制台密钥指纹脚本，初始 cloud-init 出现 degraded 警告。已关闭该可选输出，并重新创建实例检查状态。
