# 本机管理 API

请求发送到MeadowVM启动时报告的本机 HTTP 端口。CLI 优先走独立私有 Unix 套接字。只对信任的同用户进程开放。请勿把端口映射到局域网或转发给第三方。控制台和 CLI 使用同一组资源接口。

## 登录与写保护

1. `meadowvm url` 创建有效期两分钟、使用一次即失效的票据。URL 片段里的 token 由页面立即移除，用 JSON POST 到 `/api/session`，字段为 `token`。
2. 返回的 `accessToken` 在请求头中以 `Authorization: Bearer <accessToken>` 发送。有效期 12 小时，服务重启后旧会话失效。
3. GET `/api/state` 读取 csrf。除登录外，写请求另带 `X-MeadowVM-CSRF` 与 `Content-Type: application/json`。没有参数时发送 `{}`。不要记录登录地址、凭据或完整状态。
4. 返回 202 表示已受理，继续读状态确认实际结果。401 重新登录，403 核对来源和 CSRF，409 检查资源状态或参数，错误信息在 `error` 字段。实例的 `ready=true` 表示最近一次实际 SSH 登录成功，停止后会清除。

| 方法和路径 | 参数或行为 |
| --- | --- |
| GET /api/state | host、images、instances、volumes、backups 和 csrf |
| GET /api/events | 最近 200 条本地事件，新到旧 |
| POST /api/batches/preview | 仅控制台会话。action 选 start、stop、restart，ids 为 1–32 个不同 ID。回读 id、expiresAt 和逐台 items |
| POST /api/batches/confirm | 只提交预览 id，限原会话三分钟内一次，202 后需回读结果 |
| GET /api/batches 与 /api/batches/{id} | 查询本会话已提交的批次。done 为 true 时按每台的 status 和 message 核对成功、失败和跳过 |
| GET /api/agents | 返回客户端配置、近期握手和工具调用、待审核方案，不作为强身份凭据 |
| POST /api/agents/confirm 和 /api/agents/cancel | 浏览器管理员仅提交方案 id，不能在此请求中更改配置或目标 |
| GET /api/agents/jobs/{id} | 执行状态和下一步入口。Agent 进程无权通过此接口批准操作 |
| POST /api/windows-driver | ARM64 专用。获取固定的 NetKVM 文件、校验并导入只读驱动盘，已存在时重新校验 |
| GET /api/meadow | 返回可选解析器和默认选项 |
| POST /api/meadow/chat | text，另可带 conversation、instanceId、provider。detached 为 true 时清除上一台机器的关联，不可同时指定 instanceId。远程请求需 remoteConsent 为 true |
| POST /api/meadow/confirm 或 /cancel | 两条路径均以 /api/meadow 开头。提交 conversation 和 planId，限原会话一次，三分钟失效 |
| GET /api/meadow/jobs/{id} | 回读任务。accepted 或 running 需要继续等待，done 和 failed 是终态 |
| GET /api/macos | Apple 原生助手的可用性、安装与运行状态 |
| POST /api/macos/open | 在宿主桌面打开独立原生窗口，安装须在窗口内确认 |
| POST /api/secure-boot | 准备并校验固定固件，跟踪 host 的 secureBootPreparing、secureBootProblem 和 secureBootError |
| POST /api/images/{id}/verify | 异步校验已有缓存，读取 status 和 verifiedAt |
| POST /api/images/{id}/import | application/octet-stream，Content-Length 必须等于内置目录的原始长度，整包校验后发布 |
| DELETE /api/images/{id} | 仅移除无依赖且无任务运行的基础镜像缓存 |
| POST /api/images/{id}/download | 下载并校验目录内的官方镜像 |
| POST /api/instances | name、imageId、cpus、memoryMiB、diskGiB，可选 network 为 nat（默认）或 isolated |
| POST /api/instances/{id}/start-online | 浏览器会话传 confirmInstance 等于目标 ID，仅限已关机的隔离主机。显式切换 NAT 后启动 |
| GET /api/instances/{id}/log | 最近 64 KiB 串口输出，按不可信文本展示 |
| POST /api/instances/{id}/start | 启动 |
| POST /api/instances/{id}/stop-setup | 仅限本机浏览器会话，confirmInstance 必须等于目标 id。只在 setupStopAvailable 且用户明确确认退出安装时使用。不会自动强制断电 |
| POST /api/instances/{id}/stop | 请求正常关机，超时不自动断电 |
| POST /api/instances/{id}/force-stop | 强制断电，可能损坏客机数据 |
| POST /api/instances/{id}/restart | 关机成功后重新启动 |
| PATCH /api/instances/{id} | 关机编辑 cpus、memoryMiB、network、ports，四项一起提供。Windows 可额外指定 windowsNIC 为 e1000e 或 virtio，driverImageId 为额外只读盘 ID，空字符串卸载，省略保留 |
| DELETE /api/instances/{id} | 需先关机且卸载全部云盘，连同系统盘、快照、密钥一起删除 |
| POST /api/instances/{id}/snapshots | name，创建冷快照 |
| POST /api/instances/{id}/snapshots/{sid}/restore | 回滚系统盘 |
| DELETE /api/instances/{id}/snapshots/{sid} | 删除快照 |
| POST /api/volumes | name、sizeGiB，1–512 GiB |
| POST /api/volumes/{id}/attach | instanceId，每台关机实例最多 4 块独立盘 |
| POST /api/volumes/{id}/detach | 离线卸载 |
| POST /api/volumes/{id}/resize | sizeGiB，未挂载，只能增加 |
| DELETE /api/volumes/{id} | 删除未挂载盘 |
| POST /api/instances/{id}/backups | name，导出关机系统盘和 SSH 身份 |
| POST /api/backups/{id}/restore | 恢复为已关机的原身份实例，不覆盖现有资源 |
| DELETE /api/backups/{id} | 删除本机备份 |

### 宿主机登记

仅本机浏览器会话可管理宿主机。写入需要 CSRF。管理套接字、外部 Agent 和已代理的远端页面不能继续登记或打开其他节点。

| 方法和路径 | 行为 |
| --- | --- |
| GET /api/hosts | 读取缓存 hosts 和 remote 标记，不发起 SSH。远端页面只收到空列表 |
| POST /api/hosts | label、address、user 和可选 port（默认 22）。验证身份后返回登记对象 |
| POST /api/hosts/{id}/refresh | 发送 `{}`。检查返回的 online 与 error，失败时清空上次资源清单 |
| POST /api/hosts/{id}/open | 发送 `{}` 或提供运行中图形主机的 instanceId。返回临时回环 url，含一次性登录票据，严禁记录 |
| DELETE /api/hosts/{id} | 发送 `{}`。移除登记及本地网关，保留对端数据 |

### 调度与传输

仅发起端浏览器会话可操作。远端网关不能再次调度。具体流程见[0.7 使用指南](0.7.md)。

| 方法和路径 | 行为 |
| --- | --- |
| POST /api/dispatch/preview | 传下方一种任务。返回 id、expiresAt、kind、recommended 及 candidates。候选包含 hostId、label、eligible、reason、arch、cached、availableMiB 与 freeDiskGiB |
| POST /api/dispatch/confirm | 仅传 id 和 hostId。必须使用同一会话三分钟内最新的预览和其中可用的目标。返回 202 和单个任务，重复或越权提交返回 409 |
| GET /api/dispatch | 返回本会话 jobs。检查 status（running、succeeded 或 failed）、message、bytes 及可选 instanceId。bytes 仅统计发送的文件流，不含 SSH 开销 |

创建会比较本机和已登记的远端，选中本机时 hostId 为 `local`。同步和迁移只检查指定的远端。以下每行是独立的请求体，示例 ID 需替换为实际清单里的值。

```jsonl
{"kind":"create","request":{"name":"compile","imageId":"alpine-3.25.1","cpus":2,"memoryMiB":2048,"diskGiB":8,"network":"isolated","desktop":false}}
{"kind":"image","hostId":"HOST_ID","imageId":"alpine-3.25.1"}
{"kind":"migrate","hostId":"HOST_ID","instanceId":"INSTANCE_ID"}
```

同一目标同时执行一个任务，发起端最多四个并发。最多保留 128 个任务，完成记录最长保留两小时。管理进程重启会清空记录。

### 运行中的只读文件盘

仅限浏览器会话及其通过 SSH 打开的远端控制台，必须携带 Bearer 与 CSRF。路径为 `/api/instances/{id}/drop`。

- POST 使用 `application/octet-stream` 和准确的 Content-Length。第一行为 UTF-8 JSON 加 LF，最多 64 KiB。提供 instanceId、与清单完全匹配的 createdAt，以及 files 数组，每项含 name 和字节长度 size。紧随其后按清单顺序连接原始文件字节。总计最多 32 项、2 GiB。不可覆盖已挂载盘。
- DELETE 发送 JSON，instanceId 必须匹配目标。先关闭客机里正在访问盘的应用。
- 成功返回 200 和 `{"ok":true}`。在 state 中读取 dropAttached、dropBytes、dropCount，零值可省略。设备已挂载到 QEMU 不代表客机已分配盘符。详情见[文件盘指南](0.8.md)。

### 虚拟机网络

网络只允许 `isolated` 和 `nat`。后者可访问宿主机、局域网和外网。以下例子在继续隔离的同时，将客户机 TCP 80 映射为宿主机 127.0.0.1 的 18080。

```json
{"cpus":2,"memoryMiB":1024,"network":"isolated","ports":[{"host":18080,"guest":80}]}
```

## 图形与安装

通过已登录会话操作。除标明文件流的路由外，写请求均使用 JSON 和相同的 CSRF 头。

| 请求 | 说明 |
| --- | --- |
| POST /api/media?name=installer.iso&windows=true | 原始文件流，Content-Type 为 application/octet-stream，必须有 Content-Length，上限 12 GiB |
| DELETE /api/media/{id} | 仅删除没有挂载的本地介质 |
| POST /api/instances | 可选 desktop 为 true 启用图形，imageId 也可为导入成功的 ISO ID。workstation 为 true 时创建 Alpine 轻桌面。Windows ARM64 可用 useNetKVM=true 请求已准备的 VirtIO 网卡与驱动盘 |
| POST /api/instances/{id}/desktop | 返回一次性 20 秒票据，使用同源 WebSocket /api/desktop/{ticket} 连接，不要记录地址 |
| POST /api/instances/{id}/screenshot | 返回该虚拟机的 PNG 画面 |
| POST /api/instances/{id}/payload | 原始 ZIP 文件流，最多 2 GiB。只能挂到已关机的图形虚拟机 |
| DELETE /api/instances/{id}/payload | 卸载测试包，不删除上传方原文件 |
| POST /api/instances/{id}/eject | 从关机实例永久弹出安装盘，保留本机镜像库副本 |
| POST /api/instances/{id}/setup | 对运行中的轻桌面重试失败的初始化 |

ISO 实例的 ready 只表示虚拟设备已启动，不代表客户机已装好或 SSH 可用。轻桌面要额外检查 setup 为 ready。键鼠输入的自动化接口只通过 CLI 的私有 Unix 套接字开放。
