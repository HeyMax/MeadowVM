# 一起开发 MeadowVM · Contributing

[查看开放方向](ROADMAP.md) · [分享一次试用 / Share a test](https://github.com/HeyMax/MeadowVM/issues/new?template=field-test.md) · [提出一个场景 / Suggest a workflow](https://github.com/HeyMax/MeadowVM/issues/new?template=workflow.md)

欢迎用中文或英文提交问题和小改动。第一次参与可以从复现一个界面问题、完善一个错误提示、验证一种 Linux 镜像或补一条测试开始。架构和扩展示例见[开发地图](docs/architecture.md)。

1. Fork 仓库，从 main 新建分支。一个 PR 尽量解决一个用户问题。涉及磁盘格式、默认权限或新依赖时，先描述兼容和回退方案。
2. 在 macOS 或 Linux 上安装 Go 1.23+。运行下方检查。改界面时按[浏览器指南](web/tests/README.md)实际点过流程。缺少硬件时写明未测项即可。
3. 提交预期、实际结果和验证范围。区分模拟数据、交叉编译、软件模拟和真实硬件。真实客机测试只用可销毁的独立环境。
4. 保留已有虚拟机的网络、身份和磁盘。新建默认 NAT，用户明确选择隔离时不能自动放开。不要让备份恢复或旧版自动化授权扩大联网范围。
5. 不上传主机名、私有路径、登录链接、密钥、系统镜像或未脱敏的截图。安全问题请按[安全说明](SECURITY.md)私下报告。

```sh
go test -race ./...
go vet ./...
python3 scripts/check-catalog.py --offline
```

Pull requests run on temporary GitHub-hosted Linux workers with read-only repository access. The KVM lab is a separate maintainer-triggered workflow on the default branch. Its public HTTPS probe is opt-in. Contributors do not need a cloud account or a second computer.

English and Chinese contributions are welcome. Fork the project, create a focused branch, run the checks above and describe what you tested. Include host OS, CPU architecture, accelerator, guest image and boot stage for compatibility reports. Mark simulated or untested paths clearly. Preserve existing guest identity, disk formats, explicit isolation and approval boundaries. Keep the UI self-contained and review [third-party licenses](web/vendor-licenses/README.md) before changing the viewer.
