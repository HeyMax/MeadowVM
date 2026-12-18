# 控制台浏览器冒烟测试

在仓库根目录运行。测试会启动独立的无头 Chromium，拦截页面发出的请求，用内存中的数据模拟 API。它不会启动 MeadowVM、读取真实登录令牌或创建 QEMU 实例。测试脚本和 Playwright 都不会打进控制台二进制。

## 已有 Node.js 和 Playwright

```sh
node web/tests/console.cjs
# 只运行批量操作场景
MEADOWVM_ONLY_BATCH=1 node web/tests/console.cjs
# 只检查联网启动和多宿主机管理
MEADOWVM_ONLY_FLEET=1 node web/tests/console.cjs
node web/tests/meadow.cjs
node web/tests/agents.cjs
```

如需保存截图，可以设置 `MEADOWVM_UI_SCREENSHOTS`。若已有兼容的 Chromium 可执行文件，可通过 `MEADOWVM_CHROMIUM` 指定路径。

```sh
MEADOWVM_UI_SCREENSHOTS=.local/ui-smoke node web/tests/console.cjs
```

## 临时安装测试工具

只有测试需要 Node.js、npm 和 Playwright。以下命令把依赖装到临时目录，不会在仓库中添加 npm 配置或锁文件。

```sh
tools_dir="$(mktemp -d)"
npm install --prefix "$tools_dir" --no-save --no-package-lock playwright
"$tools_dir/node_modules/.bin/playwright" install chromium
NODE_PATH="$tools_dir/node_modules" MEADOWVM_UI_SCREENSHOTS=.local/ui-smoke node web/tests/console.cjs
```

## 覆盖范围

- 登录票据从地址移除、会话重载、401 清理，所有写操作校验 Bearer 和 CSRF，普通请求采用 JSON，ISO 和 ZIP 使用原始二进制文件。
- 创建表单校验、409 后保留输入并重试、SSH 命令显示和复制入口、日志纯文本展示、开关机、重启、强制关机、异常状态重试。
- 运行中禁用快照操作，验证恢复和删除的确认文案、取消无写入、确认只写一次。
- 云主机多选、仅选当前筛选结果、最多 32 台、清空和退出。检查批量启动、正常关机、重启预览，以及 WinPE、桌面安装、关机待处理和异常主机跳过原因。取消、过期、主机状态变化或回执目标异常时禁止提交。模拟双击、409、队列进度、刷新回显、重选失败项与窄屏布局。测试不会访问真实虚拟机。
- 云盘创建、扩容、挂载、卸载与删除。挂载后禁止删除主机和云盘，运行中禁用卸载，卸载冲突可取消和重试。
- 关机后修改 vCPU 和内存、NAT 风险确认、本机 TCP 映射数量与重复端口校验、SSH 页网络信息同步。
- 检查快速创建、Linux 桌面、命令行和 Windows 安装时的 NAT 默认值，选择隔离后切换用途、刷新和重试仍保留选择。已有隔离主机按普通启动保持原配置，联网启动单独确认，检查取消、并发状态变化及单机范围。
- 在「宿主机」检查列表异常与重试、地址及用户校验、SSH 模拟失败、登记后重载、待检查状态、手动刷新、离线提示、资源和云主机概况、取消纳管。新标签页由浏览器上下文统一拦截，验证控制台及桌面链接、无效链接阻止、无 opener、远端身份提示和禁止从远端继续纳管。此过程不运行 SSH，不连接远端。
- 创建备份、原机存在或同名时阻止还原、还原及删除的二次确认、还原后显示隔离网络和空映射。
- 镜像下载进度、搜索过滤、事件列表、宿主环境告警、浅色和深色主题、移动布局和超长命令换行。
- 镜像版本搜索、缓存删除确认、引用阻止、最低配置、已停用版本禁建、QCOW2 大小检查和文件导入、重新校验、macOS 面板入口、Windows 固件准备、重试和旧机提醒。
- Meadow 离线指令、云模型同意、多轮修改、过期和放弃、两项任务异步完成和失败、链接白名单、上下文解绑和窄屏布局。只使用模拟响应，不会调用模型。
- 一键创建 Linux 轻桌面或命令行服务器。键盘切换桌面、服务器、ISO 三种用途。桌面安装等待、安装中、失败后重试及安装完成时，确认当前画面不会被轮询卸载。
- 自定义 Linux 图形控制台，ISO 拖放、文件选择与导入，Windows 依赖不足时禁用安装，强制图形控制台、最低规格、卸载安装盘及删除。
- 模拟图形会话、会话失败后重连、全屏轮询、组合键、断开和重连、切换标签释放连接。使用有效及无效的桌面深链接，验证登录票据已被移除。
- 游戏 ZIP 挂载和移除，已挂载时不显示覆盖入口。
- Agent 接入页的四个客户端、命令和配置复制、握手与调用记录、全局提醒、过期和被替换的方案、重复点击、跨页冲突、任务成功或失败、后台标签暂停、登出清理及图形桌面焦点保护。`agents.cjs` 只使用模拟客户端记录和剪贴板，不能据此认定第三方客户端已经连通。

脚本会输出实际工具版本。默认依次执行多宿主机与联网、控制台、批量操作三个场景，分别输出以 `PASS local default/online start`、`PASS 53 writes, including 11 deletes` 和 `PASS batch selection` 开头的验收结果。测试中的 503、409 和 401 由模拟接口主动返回。

浏览器拦截器只在测试中用 `fake-desktop.js` 代替图形传输组件。它会绘制带有 UI TEST 字样的画面，用于检查挂载节点、全屏和会话生命周期，不包含真实桌面数据。

本套件验证前端交互和发出的请求。虚拟机启动、快照数据回滚、持久化、SSH 实际登录等仍需走真实后端验收。
