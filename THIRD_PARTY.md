# 第三方组件与二进制声明

中继直接依赖 [Pion WebRTC v4](https://github.com/pion/webrtc) 和 [Pion ICE v4](https://github.com/pion/ice)。其他模块包括 Pion DataChannel/DTLS/SCTP/SDP/RTP/RTCP/SRTP/STUN/TURN/Transport、google/uuid、wlynxg/anet，以及 Go x/crypto、x/net、x/sys、x/time。固定版本以 `go.mod`、`go.sum` 为准。

本仓库原创代码的 MIT 许可不替代这些模块和 Go 标准库的许可。`licenses/` 保留上游 LICENSE、COPYING、NOTICE、COPYRIGHT、PATENTS 等材料，`components.json` 记录模块版本、附件名称及 SHA-256。

## 发布包内的材料

使用 `go run ./cmd/release -goos windows -goarch amd64` 或 `go run ./cmd/release -goos linux -goarch amd64`。生成的 ZIP 包含：

- 目标平台中继程序。
- 本仓库 `LICENSE`、`LICENSE_SCOPE.md`、`NOTICE`、本文及 README。
- `go.mod` 与 `go.sum`，用于追溯依赖声明。
- `licenses/BUILD-INFO.json`：从目标程序读取的 Go 版本、实际模块和构建设置。
- `licenses/components.json`：对应模块及工具链的声明文件清单。
- `licenses/` 内对应的上游许可证与专利声明。
- `SHA256SUMS`：包内文件的校验值，文件名统一使用 `/`。

工具按目标二进制的依赖生成声明，不把仅供测试/发布工具使用的依赖当作中继运行依赖。模块版本不匹配、替换模块无法对应或 Go 工具链版本不一致时停止打包。`CGO_ENABLED=0` 用于中继构建；本包不包含桌面采集器、驱动、Canvas 或 MeshAgent。

`make notices` 仍用于维护仓库内当前主机构建快照；手工构建程序时可用 `go run ./cmd/notices -binary <程序路径> -out <独立目录>` 收集对应声明。不要把其他构建的声明目录直接当作当前二进制的材料。
