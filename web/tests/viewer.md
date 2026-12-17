# 图形桌面独立测试

在仓库根目录运行 `go test -race -count=1 ./internal/display` 可验证二进制双向传输、断线和上下文取消、来源限制、拒绝文本和超大消息、无效握手与套接字检查。测试需要允许本机回环端口和 Unix socket。

## 真实浏览器与 QEMU

需要 `qemu-system-x86_64`、Python Playwright 和 Chromium。脚本用 TCG 仿真，无需 KVM。指定现有的 Python 和 Chromium 路径，或使用默认 Playwright 浏览器。

```sh
export MEADOWVM_VIEWER_PYTHON="$(command -v python3)"
# export MEADOWVM_CHROMIUM=/path/to/chromium
go test -count=1 -v -run '^TestBrowserDesktop$' ./internal/display
```

Go 测试启动独立的临时 QEMU、Unix socket 和随机本地端口，载入只回显键盘输入的 512 字节引导程序。客机不配网卡，不读取用户实例。测试分别覆盖免密码控制台和临时密码认证。浏览器点击进入画布并输入文字，验证像素变动、外部输入焦点、全屏缩放、断开后重新连接及取消密码输入。测试同时检查 QEMU 实际接收到鼠标按下、释放及 Ctrl+Alt+Delete 的按键事件。独立测试不覆盖上层管理 API 授权或外部 SSH 隧道，需额外集成验证。

构建校验见[第三方许可和重建说明](../vendor-licenses/README.md)。
