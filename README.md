# eucli-search

纯标准库 Go 编写的插件化多供应商 AI 搜索独立单体 CLI（命令名 `esearch`，零第三方依赖）。

**职责边界**
- 负责：提供统一搜索引擎调度内核——权威模式注册表与确定性意图路由、并发多引擎 RRF（k=60）融合、慢节点截断、链式降级与残缺结果自动补量、单引擎多 Key 轮换、跨进程阶梯冷却、全量密钥脱敏、免费本地正文直抓（带 SSRF 守卫）、双模插件协议（`declarative` 声明式包 + `executable` 原生 stdio JSON）以及单仓静态商店索引的安全安装/更新/回滚流水线。
- 不负责：在 CLI 本体中内置任何商业或垂直搜索引擎供应商；所有供应商插件源码、静态商店索引与插件 Release 均托管于独立的 `eucli-search-plugins` 仓库。

## 场景速查

- **查看帮助与离线指南**：运行 `go run ./cmd/esearch --help` 看命令手册，`go run ./cmd/esearch guide` 浏览内嵌体系文档（含双模插件协议规范）。
- **浏览与安装插件**：运行 `esearch plugin catalog` 查看内置源清单，`esearch plugin install <id>` 安全下载校验并激活插件。
- **改动验收**：快速本地门禁运行 `go -C .dev-tools run ./cmd/run-actions --root .. verify-fast`，全量离线验收运行 `verify-all-local`。

## 完整总目录

### 一、使用、协议与开发文档（[文档总索引](docs/README.md)）

| 章节 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [体系概览](docs/overview.md) | 独立单体架构边界、零内置供应商原则、权威模式表与核心治理机制（内嵌为 `guide overview`） | 首次接触 `esearch` 或理解整体架构心智时 |
| [配置、搜索与安全写操作](docs/usage.md) | 便携数据目录、多 Key 配置、双模输出、退出码、文件/`stdin` 通道与乐观锁（内嵌为 `guide usage`） | 调用 CLI、接入 AI Agent 或配置供应商凭据时 |
| [调度策略体系与自定义编排指南](docs/dispatch.md) | 五种内置派单算法、命名策略预设、供应商顺位/白名单、模式绑定与 O(1) 轮询游标（内嵌为 `guide dispatch`） | 想自定义默认供应商顺位或按场景编排省钱/竞速/轮询策略时 |
| [双模搜索供应商插件协议（v1）](docs/plugin-protocol.md) | 声明式 `spec.json`、可执行插件 stdio NDJSON 协议与静态索引安装安全契约（内嵌为 `guide protocol`） | 开发、调试或打包外部供应商插件时 |
| [构建、验证与发布](docs/development.md) | 静态可复现编译、分层验证动作与三平台云端发布流程 | 本地编译、跑全量门禁或准备发版时 |

### 二、开发与治理支撑底座（[开发工具总索引](.dev-tools/README.md)）

| 模块 / 工具 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [共享支撑底座 (`common/`)](.dev-tools/common/README.md) | 零依赖公共支撑：自隔离会话、进程树回收、哨兵目录、零污染守卫、造数引擎与 CI 路由 | 维护或扩展仓库级验证原子时 |
| [跨平台动作执行器 (`run-actions`)](.dev-tools/cmd/run-actions/README.md) | 按 `eucli-run.json` 顺序编排薄封装动作并带循环调用栈保护 | 维护分层验证入口时 |
| [云端 CI 路由器 (`ci-route`)](.dev-tools/cmd/ci-route/README.md) | 将 `verify-all` / `verify-instances` 默认路由云端 CI 并保留 `*-local` 兜底 | 排查云端验证路由或离线兜底时 |
| [测试数据生成器 (`eucli-testdata`)](.dev-tools/cmd/eucli-testdata/README.md) | 确定性外部目录测试数据生成器（`list` / `generate` / `clean`） | 准备隔离测试数据时 |

### 三、独立验证原子（均可独立直调且自带负向反证）

| 验证原子 | 干嘛的 | 覆盖边界 |
| --- | --- | --- |
| [静态文档体检 (`verify-doc-check`)](.dev-tools/cmd/verify-doc-check/README.md) | `edm` 严格一跳文档门禁与双项负向反证 | 死链、野文档、一跳深度与依赖锚点 |
| [静态密钥扫描 (`verify-secret-scan`)](.dev-tools/cmd/verify-secret-scan/README.md) | `gitleaks` 三模式脱敏扫描与陷阱负向反证 | 工作区、暂存区、全历史与官方规则继承 |
| [静态代码检查 (`verify-static-lint`)](.dev-tools/cmd/verify-static-lint/README.md) | `gofmt`、`go build`、`go vet` 与 `golangci-lint` | 根 CLI 模块与 `.dev-tools` 双模块基线门禁 |
| [单一事实源基线 (`verify-ssot`)](.dev-tools/cmd/verify-ssot/README.md) | 自动核对根清单版本一致性与单一事实源基线 | 跨清单版本漂移与畸形清单拦截 |
| [多栈 Lint 配置基线 (`verify-lint-baseline`)](.dev-tools/cmd/verify-lint-baseline/README.md) | 扫描并核对仓库多栈 Lint 配置基线 | 嵌套子项目与配置漂移拦截 |
| [硬编码超时反模式基线 (`verify-timeout-baseline`)](.dev-tools/cmd/verify-timeout-baseline/README.md) | 全仓扫描非测试源码裸写硬编码超时（`AP-01`） | Go `http.Client.Timeout` 与 `context.WithTimeout` 内联字面量拦截 |
| [代码不变量静态门禁 (`verify-code-invariants`)](.dev-tools/cmd/verify-code-invariants/README.md) | 零误报 Go AST 结构性缺陷拦截（`INV-01`/`INV-02`） | `time.Duration` 非纳秒 JSON 单位错配与 CLI 双 JSON 输出拦截 |
| [安全策略双面判定 (`verify-security-policy`)](.dev-tools/cmd/verify-security-policy/README.md) | 高危必拦与正常样本防误杀双面安全策略门禁 | SSRF 守卫（含 TUN Fake-IP 防误杀）、ZipSlip 拦截与全量密钥脱敏 |
| [测试体系元自检 (`verify-test-system`)](.dev-tools/cmd/verify-test-system/README.md) | 校验测试治理体系自身全部技术栈无关硬规范 | 隔离、原子、Lint/密钥/Git/CI、单文件行数红线与一跳文档 |
| [隔离与进程树自检 (`verify-isolation`)](.dev-tools/cmd/verify-isolation/README.md) | 真实探针黑盒验证五项隔离与进程树不变量 | 并发、锁/端口冲突、优先级、孙进程清零与零污染 |
| [测试数据端到端验收 (`verify-testdata`)](.dev-tools/cmd/verify-testdata/README.md) | 校验造数确定性指纹、追加保旧与路径守卫 | 全生命周期与源码树零污染 |
| [可复现构建验收 (`verify-repro-build`)](.dev-tools/cmd/verify-repro-build/README.md) | 双目录独立缓存验证正式 CLI 二进制 SHA-256 逐字节一致 | 校验 `./cmd/esearch` 可复现构建与 `--version` 探针 |
| [性能基准验收 (`verify-benchmark`)](.dev-tools/cmd/verify-benchmark/README.md) | 预热加多轮采样的中位数/P95 性能门禁原子 | 绝对阈值与基线回归门禁 |

### 四、按仓定制占位入口

| 占位入口 | 对应场景 | 处理方式 |
| --- | --- | --- |
| [功能正确性 (`verify-functional`)](.dev-tools/cmd/verify-functional/README.md) | 业务逻辑契约、异常分支、历史回归与属性/模糊测试 | 已由 `internal/` 单测与 `tests/` 契约/E2E 覆盖 |
| [数据迁移与恢复 (`verify-data-migration`)](.dev-tools/cmd/verify-data-migration/README.md) | 本地持久化跨版本升级、旧版兼容、回滚与局部损坏防护 | 读旧写新配置兼容与损坏快速失败 |
| [扩展安装与破包拦截 (`verify-extension-install`)](.dev-tools/cmd/verify-extension-install/README.md) | 插件动态安装、更新、SHA-256 校验、ZipSlip 拦截与失败自动回滚 | 已由 `internal/pluginmgr` 覆盖 |
| [子进程安全与进程树 (`verify-subprocess-safety`)](.dev-tools/cmd/verify-subprocess-safety/README.md) | 可执行插件子进程超时取消与强杀清理 | 已由 `internal/pluginexec` 覆盖 |
| [云端构建缓存互通 (`verify-build-cache`)](.dev-tools/cmd/verify-build-cache/README.md) | 日常 CI 与发版流编译缓存互通核对 | 对应 `.github/workflows/ci.yml` 与 `release.yml` |
| [路径与文件名函数化归口 (`verify-path-centralization`)](.dev-tools/cmd/verify-path-centralization/README.md) | 配置、冷却、插件与插件数据目录统一由 `internal/datadir` 派生 | 集中收敛，消除硬拼接 |
