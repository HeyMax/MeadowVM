# MeadowVM 图形控制台的第三方代码

发行时请将本目录整体与二进制文件一起提供。浏览器只加载随程序内嵌的 `web/viewer.js`。运行时不需要 Node、npm、CDN 或单独的 WebSocket 服务。

| 组件 | 版本和来源 | 许可与对应源码 |
| --- | --- | --- |
| Gorilla WebSocket | [v1.5.3](https://github.com/gorilla/websocket/tree/v1.5.3) | [BSD-2-Clause](Gorilla-WebSocket.BSD-2-Clause.txt)，Go 模块摘要见仓库 `go.sum` |
| noVNC | [1.7.0](https://github.com/novnc/noVNC/tree/63107bd06d9e1f6136ff21aeda8cd62cbf0d433e) | [MPL-2.0](noVNC.MPL-2.0.txt)，[许可说明](noVNC.LICENSE.txt)，[作者](noVNC.AUTHORS.txt)，[DES 原始归属](noVNC.DES-LICENSE.txt) |
| pako | 随该版本 noVNC 分发，位于源包的 `package/vendor/pako/` | [MIT](pako.LICENSE.txt)，保留文件头中的附加声明 |

## 对应源代码及可重复构建

noVNC 核心代码及其修改按 MPL-2.0 提供。目录内包含[完整上游 npm 源包](novnc-1.7.0-source.tgz)、[可读修改脚本](viewer-source/prepare.cjs)、[MeadowVM 适配代码](viewer-source/viewer-entry.js)及锁定的构建依赖。未使用 noVNC 自带网页、字体或图标。修改关闭需要顶层 await 的 H.264 能力探测，以便直接加载经典脚本，并让画布失焦时释放按下的按键。适配代码适用 MeadowVM 的 MIT 许可。

- [上游 npm 源包地址](https://registry.npmjs.org/@novnc/novnc/-/novnc-1.7.0.tgz)
- 上游源包 SHA-256 为 `32689f18d6abe96bc6530828a6bd0b9ae33bda07c083a6575ed255b5a8f2e903`。构建脚本会额外核对 npm SHA-512。
- 构建工具为 Node、npm、OpenSSL、tar 和 esbuild 0.27.4。esbuild 仅用于构建。构建期间在临时目录解包，结束后自动清理。

在源码仓库根目录运行以下命令，逐字节比对现有产物。

```sh
sh web/vendor-licenses/viewer-source/build.sh --check
```

去掉 `--check` 即可重新生成 `web/viewer.js`。npm 缓存已有对应平台工具时，可设置 `npm_config_offline=true` 离线重建。仅持有二进制发行包时，可将此目录放到 `web/vendor-licenses` 下运行同一脚本，生成可独立检查的文件。
