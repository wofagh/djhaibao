# DJ 海报（开发预览）

Go 编写的媒体服务端项目。**这只是第一阶段原型，不是可替代 Emby 的正式产品，切勿暴露公网或存放重要数据。**

## 当前已有

- Linux x86-64 / ARM64 交叉编译；基础网页通过 HTTP Basic Auth 验证（管理员用户名 `admin`，密码由环境变量设置）。
- 配置文件指定本地或 WebDAV 媒体库；手动扫描视频；本地文件和 WebDAV 转发支持 Range。
- WebDAV 异地媒体默认直连，单片转发设置默认关闭并保存；全局强制转发优先于单片设置。
- 网页播放时转码选项默认关闭且不保存；总开关关闭时禁止转码。**转码功能本身尚未实现：打开时返回 501，不会暗中转码。**
- 不可用媒体库在扫描失败时保留先前索引；WebDAV 密码由环境变量提供，不返回给网页客户端。

## 尚未实现 / 限制

- **没有 Emby 兼容 API，也没有对 Android、Android TV 或 Apple TV 客户端完成测试。** 官方客户端界面不能假定由服务端网页控制。
- 未实现 FFmpeg 转码、媒体刮削、豆瓣/TMDB 接入、海报存储、电视剧层级、播放进度、多用户、Web 配置媒体库、定时扫描、系统服务和 iStoreOS 安装包。
- 需要认证的 WebDAV **不支持直连**，需启用单片转发或全局强制转发；无凭据的直连仅返回 URL，实际可用性取决于 WebDAV 授权、网络、浏览器跨域与媒体格式。
- WebDAV 扫描只支持不重定向的 Depth: 1 PROPFIND；单次响应最多 4 MiB，最多 10000 个目录、50000 个视频、32 层目录。支持范围取决于 WebDAV 服务器。
- 示例采用 Basic Auth，默认只监听 127.0.0.1。HTTP 不加密账号密码；如需局域网访问，也应通过受信任的 HTTPS 反向代理并限制访问。程序还没有登录限速或完善安全审计。
- 当前用本地 JSON 文件保存索引和策略，不是最终规划的 SQLite；不支持多个服务实例共享数据目录。环境变量也可能被同一机器上有足够权限的进程读取。
- 不修改媒体文件；本地扫描忽略符号链接。不会对视频格式、字幕或客户端播放能力作兼容承诺。

## 构建与运行

需要 Go 1.23 或更新版本。复制并修改配置，移除不需要的示例媒体库。路径必须为服务进程可读取的路径。

```sh
cp config.example.json config.json
# 编辑 config.json，配置数据目录和媒体库
export DJHAIBAO_PASSWORD='请替换为至少12个字符的强密码'
# 仅配置了 WebDAV 凭据环境变量名时需要设置：
export DAV_USER='你的WebDAV用户名'
export DAV_PASSWORD='你的WebDAV密码'
go build -o djhaibao ./cmd/djhaibao
./djhaibao -config config.json
```

访问 `http://127.0.0.1:8096/`，用户名为 `admin`。不要把真实密码、真实配置或数据目录提交到仓库。WebDAV URL 不能包含密码或查询参数；配置了凭据变量名时，如果环境变量缺失服务会拒绝启动。

```sh
# 交叉编译
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o djhaibao-amd64 ./cmd/djhaibao
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o djhaibao-arm64 ./cmd/djhaibao
# 自动化测试
go test -race ./...
```

## 后续阶段

1. 安全的 WebDAV 直连授权与真实服务器验证。
2. FFmpeg 转码与临时播放策略；任务数限制与安全审计。
3. 海报与刮削数据的本地 / WebDAV 存储，以及豆瓣优先、TMDB 兜底（在核实接口授权后接入）。
4. Emby 协议按目标客户端逐项实现与测试，评估网页/官方客户端定制可能性。
5. Debian / iStoreOS 服务管理、实际硬件测试与发布包。
