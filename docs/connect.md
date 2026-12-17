# 在 Windows 电脑上连接自己的 Mac

MeadowVM Connect 是单独的 Windows 伴侣。它在 Windows 本机打开一个网页，经 OpenSSH 连接你有权使用的 Mac 上的「屏幕共享」。你看到的是那台 Mac 的当前桌面，坐在 Mac 旁边的人也能看到操作。

需要有一台实际可用的 Mac。这个程序不会在普通 PC 上本地安装 macOS，也不提供共享账号或 Mac 服务器。请核对适用版本的 [Apple 软件许可](https://www.apple.com/legal/sla/)。如果只有 Windows 且无法使用任何 Mac，这个功能无法单独提供 macOS 体验。

## 第一次连接

1. 在可信的私有网络中准备好 Mac，确认有权限使用它和管理它的共享设置。请勿在路由器上将 5900 或 22 直接转发给公网。
2. 在 Mac 的「系统设置 → 通用 → 共享」找到[远程登录](https://support.apple.com/guide/mac-help/mchlp1066/mac)和[屏幕共享](https://support.apple.com/guide/mac-help/mh11848/mac)，将允许访问的用户限制为你自己的账号。VNC 模式需要在屏幕共享设置里单独允许 VNC 查看器并设置独立密码。请先阅读 [Apple 的兼容性及安全说明](https://support.apple.com/guide/remote-desktop/apde0dd523e/mac)。如果单位策略不允许，不要开启这些设置。
3. 在 Windows 的「可选功能」中确保安装了 OpenSSH 客户端。下载与你的 Windows 架构一致的伴侣压缩包，解压并双击 MeadowVM-Connect.exe。它会在默认浏览器打开回环地址。不要关闭伴侣终端。
4. 输入 Mac 的地址和 Mac 短用户名。首次连接请回到终端，与 Mac 上的 SSH 主机公钥指纹核对后再确认。可使用 Windows OpenSSH 的标准密钥登录。网页登录框只接收 VNC 密码。SSH 认证由系统 OpenSSH 负责。
5. 如果 Mac 已满足 [Skydive 官方要求](https://learn.chatgpt.com/docs/features/skydive)，可在 Mac 桌面内打开并使用文字输入。不会把 Windows 麦克风转给 Mac，也不会提供额外订阅或设备权限。
6. 结束时按「断开」并在 Windows 伴侣终端按 Ctrl+C。若不再需要，可在 Mac 上关闭此前启用的共享选项。

## 范围和风险

- 只允许从当前回环网页通过短期一次性票据连接。SSH 使用系统客户端的标准密钥与 known_hosts，经标准输入输出转发到目标 Mac 自己的 127.0.0.1:5900，不在 Windows 机器开放另一个 VNC 端口。
- 经 SSH 传输并不会自动关闭 Mac 自己的 VNC 监听。传统 VNC 验证较弱，需使用可信隔离网络、独立密码和合适的防火墙。如果无法限制访问，建议不要启用传统 VNC。伴侣不会自动更改系统共享或防火墙。
- 当前仅支持标准密码型 VNC。若 Mac 只接受 Apple Remote Desktop 专用认证，或禁止 SSH TCP 转发，连接会失败。若终端无法交互式认证，请先在 Windows 官方 OpenSSH 客户端完成一次正常的登录验证，再使用同一用户密钥。
- 已验证跨平台构建、浏览器交互、会话权限和 RFB 数据通道。尚未在一对真实的 Windows 和 Mac 设备上完成 Apple 屏幕共享和 Skydive 验收。
