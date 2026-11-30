# WebDAV 安全直连网关（实验代码）

实验分支已把签名链接接入服务端播放策略，并新增独立网关进程的实验代码；并提供按 WebDAV 媒体来源的网页开关。开关默认关闭且保存；未配置网关时不可开启，且仅能通过测试配置完成网关配置。**尚未实现网关安装器、网页配对和正式发布，不可部署使用**。仍需安全配对与密钥管理、证书管理、安装/升级、反向代理日志脱敏、链接续期、真实 iStoreOS 和客户端验证以及安全审查。

设计目标：播放器连接来源端网关；网关以账号密码访问配置的 WebDAV，媒体数据不经 DJ 海报主服务器。仅处理 GET/HEAD，转发 Range；签名链接是可复用的持有者凭证，有效期内泄露即可被使用。链接包含可解码的媒体相对路径，不应写入日志。签名密钥不应出现在 URL、日志或客户端配置中。默认上游应使用可信 HTTPS；本机回环地址允许 HTTP。服务端仅接受 HTTPS 网关地址。实验链接有效期为 6 小时，尚无自动续期，长时间暂停或播放可能失效。正式部署时网关对外也必须使用可信 HTTPS。

除了模拟服务器，联调测试还可通过环境变量 `DJ_TEST_GOWEBDAV` 指向独立构建的 GoWebDav 二进制。已选用 iStore 软件包源码清单所引用的 [1715173329/gowebdav v0.0.3](https://github.com/linkease/istore-packages/blob/main/gowebdav/Makefile)，并验证源码包 SHA-256；通过临时只读目录和测试账号进行联调。该测试不代表用户设备上的 iStoreOS、具体版本或浏览器已验证。测试二进制和源码不包含在本仓库内。不要开放公网或替换现有服务。

```sh
DJ_TEST_GOWEBDAV=/path/to/isolated/test/gowebdav go test -race ./internal/gateway
```

独立网关进程测试使用隔离的测试证书和账号，`tests/gateway_daemon_test.py` 接受 `DJ_TEST_GATEWAY_BIN`、`DJ_TEST_GOWEBDAV`、`DJ_TEST_CERT_DIR`；证书目录应包含仅供测试的 `test-cert.pem` 和 `test-key.pem`，证书必须包含 127.0.0.1 的 SAN。该测试不会创建或修改设备上的服务。

网关开关状态保存在媒体服务的数据目录；密钥不会在状态 API 中返回。全局强制转发或单片转发开启时，仍优先使用转发。
