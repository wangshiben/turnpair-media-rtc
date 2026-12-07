# TurnPair Media RTC：可选的 WebRTC 媒体中继

turnpair-media-rtc 是 turnpair 的可选 UDP 媒体通道。它用 Pion WebRTC DataChannel 把已有的 SDM1 音视频包发给浏览器，不负责采集或转码，也不需要单独安装常驻服务。每个视频租约使用独立进程和 UDP 端口；RTC 不可用时由网关回退到 WSS。

当前连接只支持 UDP4，不使用 STUN/TURN 或 TCP 候选。公网部署需要配置可达的 UDP 端口。


中继通过 Pion WebRTC v4 数据通道转发原始 SDM1 包，采用 MIT 许可证。媒体采集和编解码由两端负责，Node 网关负责鉴权、控制权、租约归属和 WSS 回退。每个视频租约启动一个子进程并独占一个 UDP4 套接字。标准输入结束、租约取消、通道关闭或进程出错时释放资源，无需安装常驻服务。

## 构建与验证

根 [LICENSE](LICENSE) 继续用于已有 MIT 原创代码；第三方边界见 [LICENSE_SCOPE.md](LICENSE_SCOPE.md)，随包声明见 [THIRD_PARTY.md](THIRD_PARTY.md)。

发布独立二进制时使用 `go run ./cmd/release -goos windows -goarch amd64` 或 `go run ./cmd/release -goos linux -goarch amd64`，产物位于 `.local/releases/`，也可用 `-out` 指定目录。命令自动构建程序并附上与该二进制匹配的模块、工具链声明及文件哈希；普通 `make build` 仍用于开发集成。

启用 Go 工具链自动下载，具体版本见 `go.mod`。运行竞态检测还需要 C 编译器。

```sh
make test vet build windows notices
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

构建禁用 CGO，产物为 `.local/runtime/media-rtc` 和 Windows amd64 版本的 `.local/runtime/media-rtc.exe`。可通过 `OUTPUT_DIR` 指定输出目录，通过 `GO` 指定工具链。`make notices` 会列出编入程序的依赖，将其上游许可证和专利声明复制到 `licenses/`，并记录 SHA-256。分发二进制时须同时提供这些文件和本目录的 `LICENSE`。

Pion 及中继所含依赖使用 MIT 或 BSD 许可证，中继未引入 GPL 或 AGPL 组件。网关及其他 Windows 组件的许可需分别审核。为修复 GO-2026-5942，`x/net` 版本至少为 v0.56.0。发布前应重新运行漏洞检查。

## 标准输入输出协议

标准输入首行为可信网关提供的 JSON 配置，以换行符结束。

```json
{"sdp":"v=0\r\n...","publicIp":"203.0.113.10","minPort":4100,"maxPort":4101}
```

`publicIp` 可选。ICE 只使用 UDP4 本机候选地址，不使用 STUN、TURN 或 TCP。进程在含两端的指定范围内独占绑定第一个可用 UDP 端口。使用公网 IP 时，范围内每个端口都须预先配置内外同端口的 UDP 映射。IP、端口和可执行文件路径只能来自可信配置。示例值仅供部署参考。每个并发租约需要一个空闲的映射端口。没有可用端口时，进程以非零状态退出，网关可继续使用 WSS。

浏览器在创建 SDP offer 时须创建两个数据通道。`sdm-video` 可靠且有序，`sdm-audio` 无序，并须设置大于零的 `maxPacketLifeTime`，例如 120 毫秒。标准输出每行一条 JSON 消息。

```json
{"type":"answer","sdp":"v=0\r\n..."}
{"type":"ready"}
{"type":"keyframe"}
```

两个通道均打开后发送一次 `ready`。每 250 毫秒最多发送一次 `keyframe` 请求。错误写入标准错误，进程以非零状态退出。启动后须在 10 秒内提供配置，收到配置后 ICE 与数据通道须在 25 秒内就绪。

配置行之后，标准输入重复读取 4 字节无符号大端包长和一个完整 SDM1 包。分配内存前校验包长，范围为 25 字节至 4 MiB。仅接受类型 1 的视频和类型 2 的音频，音频另设 64 KiB 上限。转发时保留包内容、时间戳、序号和包头。视频关键帧标志位于偏移 5 字节的最低位。

每条视频通道消息最大 16 KiB，**含 8 字节分片头**。前 4 字节为完整 SDM1 包长度，后 4 字节为片内数据在原包中的字节偏移，两者均为无符号大端整数。分片头后紧跟数据，同一帧的全部分片连续发送。每条音频通道消息直接携带一个完整的原始 SDM1 包。

## 背压与限制

最多排队两帧待发视频。队列溢出或通道缓冲超过 256 KiB 时，按整帧丢弃待发数据，并请求关键帧，等关键帧到达后再恢复 H.264 参考链。已经开始发送的帧须完整发送，因此缓冲可能暂时突破软上限。音频单独调度，只保留最新的一个待发包，通道缓冲阈值为 64 KiB。

视频使用可靠有序的 SCTP，丢失的分片会触发重传和队头阻塞。已交给 SCTP 的分片无法撤回。实际帧率、游戏延迟、网关自适应码率和 WSS 回退效果都取决于具体链路。浏览器遥测与自动路径选择由中继以外的组件负责。

测试会连接真实的本机 Pion 对端，验证视频分片重组、原始音频完整性、UDP4 端口独占与释放、EOF 与取消、异常或合并写入的标准输入、队列上限、关键帧恢复和并发事件限频。公网链路和真实桌面播放需在部署环境中另行实测。

## 网关集成

本仓库由 `turnpair` 在 `4e7a48e` 处拆分并保留相关文件历史。网关以 Git 子模块 `native/rtc` 固定组件版本。在网关根目录运行以下命令，将产物放入网关的运行时目录。

```sh
make -C native/rtc OUTPUT_DIR=../../.local/runtime build
```

独立构建默认输出到本仓库的 `.local/runtime`。拆仓时沿用了原有运行逻辑和协议。更新时先推送中继提交，再提交网关的子模块版本，并运行浏览器回退测试。
