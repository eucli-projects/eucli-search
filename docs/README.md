> 归属：[仓库总入口](../README.md)

# 文档总索引

本目录存放 `eucli-search`（命令名 `esearch`）的对外定稿文档；其中 `overview.md`、`usage.md` 与 `plugin-protocol.md` 直接内嵌进可执行程序供 `esearch guide` 离线阅读（单一事实源）。详细命令行参数请运行 `esearch --help`。

## 专题导航

| 文档 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [体系概览](overview.md) | 独立单体 CLI 边界、零内置供应商原则、权威模式表与调度治理 | 首次了解 `esearch` 设计心智时 |
| [配置、搜索与安全写操作](usage.md) | 便携数据目录、多 Key 配置、双模输出、语义退出码与安全写操作 | 使用 CLI、对接 AI Agent 或脚本时 |
| [双模搜索供应商插件协议（v1）](plugin-protocol.md) | 声明式插件包、可执行 stdio NDJSON 协议与静态商店索引契约 | 编写、打包或调试供应商插件时 |
| [构建、验证与发布](development.md) | 本地编译、分层验证动作、竞态检测与三平台云端发布 | 开发调试、验收改动或发版时 |
