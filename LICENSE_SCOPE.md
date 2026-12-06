# 许可证适用范围

本仓库已有的原创中继代码采用根目录 [LICENSE](LICENSE) 中的 MIT 许可证，本次保持不变。该许可覆盖项目有权授权的原创代码、工具、测试与文档；文件中的独立声明优先。

`licenses/` 保存 Go 工具链和第三方模块的原始许可证、版权与专利声明，各文件保留原条款，不受本仓库 MIT 默认许可替代。模块身份及版本见 `licenses/components.json`。根 LICENSE 不为整套网关、采集器、浏览器资源或第三方模块赋予统一许可。

`go run ./cmd/release` 的产物同时包含根 LICENSE、NOTICE、本文、THIRD_PARTY.md、目标二进制的 `licenses/components.json`、`licenses/BUILD-INFO.json` 以及对应上游声明。仓库内的 `licenses/components.json` 是一次构建快照；发布工具从当前成品读取实际模块，而不是直接复用这个快照。

对现有 MIT 文件的后续修改继续保留标记。新增第三方文件必须保留原始来源及许可，不能仅套用本仓库根 LICENSE。
