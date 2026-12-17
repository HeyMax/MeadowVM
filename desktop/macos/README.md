# MeadowVM.app

在 macOS 上双击应用，启动器会检查运行环境，启动或复用本机的 MeadowVM 服务，在默认浏览器打开控制台，然后自行退出。再次双击会申请新的登录票据。关闭浏览器不会关停云主机。

## 打包

在仓库根目录使用 macOS 的 Swift 编译器和 SDK 打包。脚本接收两个参数，即已有的可执行文件和目标应用路径。目标已存在时直接退出。

```sh
mkdir -p .build
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o .build/meadowvm ./cmd/meadowvm
desktop/macos/build.sh .build/meadowvm .build/MeadowVM.app
```

Swift 启动器同时包含 Apple Silicon 和 Intel 两个架构。脚本将 Go 可执行文件原样复制进 `Contents/Resources/meadowvm`。如果希望一个包同时支持两种处理器，可先合并 macOS 两份二进制。

```sh
mkdir -p .build
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o ".build/meadowvm-$arch" ./cmd/meadowvm
done
xcrun lipo -create .build/meadowvm-arm64 .build/meadowvm-amd64 -output .build/meadowvm-universal
desktop/macos/build.sh .build/meadowvm-universal .build/MeadowVM-Universal.app
```

使用系统 ImageIO 从 `web/mark.svg` 生成图标。产物为本地临时签名，未通过 Apple 公证。面向外部分发时需要单独处理签名、公证与下载来源验证。

## 运行边界

- 首次打开缺少 QEMU 时，若已有 Homebrew，可以明确选择安装 QEMU 和 swtpm。没有 Homebrew 则可前往其官网查看安装说明。安装命令只在用户确认后运行。
- 默认控制端口 17942 如被占用，可以在提示框选择使用系统分配的空闲回环端口。启动器不会停止占用端口的程序。
- 登录票据经匿名管道获取。启动器仅允许格式正确的 IPv4 回环控制台地址，不向标准输出、日志或其他命令行传递登录票据。浏览器会接收一次性登录链接。
- 应用不会安装全局 CLI。控制面使用普通账户的 MeadowVM数据目录，默认是 `~/.meadowvm`。单独安装 CLI 后可以用 `meadowvm down` 关闭控制面。

## 无界面回归

在仓库根目录运行 `desktop/macos/smoke.sh`。脚本在 `desktop/macos/.local/` 生成临时测试包，通过假 CLI 验证参数、重复启动、地址校验、缺失依赖、回环端口冲突、图标资源、架构和签名。端口冲突用系统分配的临时端口模拟，需允许绑定本机回环地址。测试不会打开浏览器、安装依赖、使用真实云主机或修改已有应用。
