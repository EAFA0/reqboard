# ReqBoard 工程规范

本仓库是通用、模型无关且 IDE 无关的开源项目。贡献代码、测试、示例与文档时，请遵守以下约定：

## 1. 架构边界

1. **纯 Go CLI 控制面**：ReqBoard 是需求 DAG 与客观门禁的唯一真源，纯 Go 标准库单二进制 CLI，不绑定特定 IDE 或 LSP；内置零依赖 Web UI 与 CLI 共用 Go 控制面；外部看板可消费 `reqboard status --json` 只读快照。
2. **提示词单一源**：所有内置高频 Prompt 统一维护在 `cli/internal/cmd/prompt.go`（`reqboard prompt list|render`），供 CLI、Coding Agent 与外部调度器直接调用。
3. **保持核心通用**：测试与示例使用可复现的通用占位数据（如 `example.com`、`issue_api`），不依赖本机环境路径，不将构建或打包产物（如 `*.bundle`、`bin/`）提交入库。

## 2. 提交前验证

```bash
(cd cli && go test -race ./...)
```
