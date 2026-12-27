> 归属：[开发工具总索引](../../README.md)

# `verify-code-invariants`：高信噪比代码不变量静态门禁

基于标准库 `go/ast` 扫描非测试 Go 源码，在零误报前提下拦截真实踩坑提炼出的整类结构性缺陷（支持 `--root`、`--json`、`--help`）：

- **`INV-01`（`duration-json-unit-mismatch`）**：禁止 `time.Duration`（或 `*time.Duration`）字段携带 `*Ms` / `*Sec` / `*Seconds` 等非纳秒 JSON 单位后缀，避免 Go 默认序列化为纳秒引发数量级错配；对外层须使用整型并显式调用 `.Milliseconds()` / `.Seconds()`，内部字段标记 `json:"-"`。
- **`INV-02`（`cli-json-write-not-returned`）**：`internal/cli` 子命令调用 `writeJSON` / `writeJSONRaw` 时须直接 `return`，禁止写出成功信封后继续执行并返回错误，防止 stdout 拼接出双份非法 JSON。
