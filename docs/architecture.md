# 参与 MeadowVM 开发

先选择要改的路径。每台机器的控制面只负责自己的虚拟机。只用一台电脑时，无需配置 SSH 服务器、外部数据库或集群服务。

| 想改什么 | 从哪里开始 | 如何验证 |
| --- | --- | --- |
| 界面与文案 | `web/app.js`、`web/fleet.js`，共用资源由 `web/embed.go` 提供 | [独立浏览器测试](../web/tests/README.md)，覆盖窄屏、取消、过期和失败 |
| 新增或更新系统镜像 | `internal/images/catalog.json` 和 `scripts/check-catalog.py` | 查上游签名或摘要，检查离线目录，再在相应架构启动并登录 |
| 对话和外部 Agent | `internal/meadow` 产生可审核方案，`cmd/meadowvm/mcp.go` 限制工具权限 | 检查否定语句、编辑、过期方案和越权目标 |
| 网络与生命周期 | `internal/cloud` 做校验、持久化和调度，`internal/vm` 生成 QEMU 配置并核对进程身份 | 兼容已有磁盘，分别测试默认值、显式隔离和失败回退 |
| 多宿主机 | `internal/control/hosts.go`、`internal/fleet`、`cmd/meadowvm/node.go` | 先用内存替身测试，再跑临时 Linux 验收 |
| Apple 原生客机 | `desktop/macos/guest` | 使用独立临时记录，按该目录的 README 区分离线检查和真机测试 |

## 示例：增加一种宿主机连接方式

1. 保持 `Registry` 负责登记、查重、身份固定、清单和会话生命周期。新连接器实现 `fleet.Connector` 的两个方法。先参考 `registry_test.go` 的 `fixtureConnector`。通过 `fleet.New(dir, connector)` 注入，在控制面组装位置选择实现。
2. `Inspect` 返回协议版本、稳定节点身份和清单。只有打开控制台时才返回端口和一次性票据。版本 1 的结构见 `NodeReply`。不兼容变更要升级协议并测试拒绝旧版本。禁止把私钥、完整状态、票据或控制台内容写入清单。
3. `Dial` 连接已验证对端的回环控制面，返回可关闭的双向连接。响应上下文取消。不要接受浏览器指定的命令、私钥路径、转发目标或任意 URL。新实现应当具备与 SSH 相当的身份认证和加密。
4. 复用 `gateway.go` 的独立浏览器来源、一次性票据与会话检查。脚本由本机提供。远端不能继续添加第三台宿主机。移除登记只关闭连接。
5. 运行 `go test -race ./internal/fleet`。至少覆盖冒用本机、重复节点、断线重连、身份变化、移除与刷新并发、过期票据、跨来源请求和取消后连接回收。实测时核对远端启动标识与本机资源，附脱敏结果。

## 可选的调度和传输支持

`internal/dispatch` 将资源清单转为候选列表，确认后只向选中的节点发送任务。添加只读连接器时可以仅实现 `fleet.Connector`，不要声明传输能力。要支持写入，另实现 `fleet.Sender` 并声明匹配的 `DeliveryProtocol`。必须在同一连接核实接收节点身份后，才可调用写入回调。连接取消和登记移除要能中断发送。禁止将任何请求参数拼入远端 shell。

`internal/cloud/share.go` 负责镜像完整性，`internal/cloud/transfer.go` 管理源机锁、同名检查及目标登记，`internal/backup/transfer.go` 约束文件顺序、长度和摘要。变更格式要升级协议并补拒绝旧流、截断、尾随和目标冲突测试。安装 qemu-utils 后运行 `go test -race ./internal/dispatch ./internal/cloud ./internal/backup ./internal/fleet`。

这是编译时接口。仓库不会自动加载贡献者提供的二进制或脚本。新功能应保留单机使用方式，避免把新服务变成所有人的运行依赖。
