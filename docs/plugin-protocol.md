> 归属：[文档总索引](README.md)

# 双模搜索供应商插件协议（v1）

本文件是 `esearch`（`eucli-search`）宿主与外部搜索供应商插件之间的唯一协议事实源。CLI 本体严格**零内置商业搜索引擎**，所有搜索供应商均以插件形式安装、启用、更新与卸载。

## 一、核心边界与版本策略

- **协议版本**：`protocolVersion` 当前固定为 `1`。协议版本不匹配在校验或握手阶段立即拒绝，不做隐式降级兼容。
- **零外部运行时依赖**：插件只允许以下两种形态之一：
  1. `declarative`（声明式 HTTP/JSON 插件包）：跨平台通用（`os: "any", arch: "any"`），由 `manifest.json` 与 `spec.json` 组成，无二进制分发负担。
  2. `executable`（原生可执行插件包）：零外部语言运行时依赖的单体原生可执行文件，按 `(goos, goarch)` 声明二进制相对路径，通过标准输入输出按行 JSON（NDJSON）与宿主通信。
- **插件自治隔离**：安装目录固定于 `<dataDir>/plugins/<pluginId>/`，运行态私有目录隔离于 `<dataDir>/plugin-data/<pluginId>/`；所有插件 ID、路径与归档成员严格拒绝路径穿越。

## 二、插件清单契约（`manifest.json`）

必填字段：

- `protocolVersion`：固定 `1`。
- `id`：唯一小写标识（`^[a-z0-9][a-z0-9_-]{0,63}$`）。
- `name`、`description`：人类可读名称与简介。
- `version`：三段式 SemVer（`X.Y.Z`）。
- `kind`：`"declarative"` 或 `"executable"`。
- `capabilities`：非空数组，元素取值 `"search"`、`"extract"`。
- `modes`：非空数组，声明可服务的权威搜索模式（`general`、`news`、`academic`、`scholar`、`community`、`extract`、`deep`）。
- `cliCompatibility`：可选兼容区间（`minimumVersion` 闭区间、`maximumVersionExclusive` 开区间）。
- `auth`：鉴权配置声明（`required`、`allowAnonymous`、`envVars`、`configKey`）。
- `limits`：`defaultMaxResults` 与 `maxResults` 上限。

可选自描述说明书字段（向后兼容旧版插件，强烈建议官方插件全部提供）：

- `options`：插件专属参数元数据数组，每项包含 `name`、`type`（`string` | `int` | `bool` | `enum`）、`scope`（`request` | `config` | `both`，默认 `request`）、可选 `enum`/`default`/`required`/`example` 与 `description`。宿主据此统一渲染 `esearch plugin help <id>` 参数速查表，并在执行前完成定向选项（`--option <id>.<key>=<val>`）类型/枚举快速失败校验。
- `guide`：随插件包分发的离线实战指南相对路径（通常为 `guide.md`，禁止路径穿越）。宿主自动挂载到 `esearch guide` 目录并通过 `esearch guide plugin:<id>` 与 `esearch plugin guide <id>` 统一呈现。

条件必填字段：

- 当 `kind == "declarative"` 时：同目录必须存在 `spec.json`，禁止声明 `binaries`。
- 当 `kind == "executable"` 时：必须声明非空 `binaries` 列表（每项含 `goos`、`goarch`、`path` 且路径位于插件目录内）以及 `stopTimeoutMs > 0`。

## 三、声明式插件规范（`spec.json`）

声明式插件描述标准 HTTP/JSON 搜索与正文提取接口，由宿主通用执行引擎直接运行：

- `baseUrl`：默认接口根地址（可在用户配置中按插件覆写 `baseUrl`）。
- `operations`：映射 `"search"`、`"extract"`、`"health"` 三个操作：
  - `method`（`GET`/`POST`）、`path`、可选 `modeOverrides`（按模式覆写路径、查询参数或请求体字段）。
  - 鉴权注入：`authHeader`（指定头名与前缀，仅持有 Key 时注入）、`authQueryParam`、`authBodyField`。
  - 参数模板：`queryParams` 与 `bodyTemplate` 支持 `{query}`、`{url}`、`{maxResults}`、`{timeRange}`、`{language}`、`{zone}`、`{domain}`、`{tag}`、`{country}`、`{startDate}`、`{endDate}`、`{searchDepth}`、`{topic}`、`{option.<k>}`、`{config.<k>}` 与类型指令（`$maxResults`、`$includeContent`、`$includeAnswer`、`$option:<k>`），缺失可选参数自动省略。
  - 响应解析：`codeField`/`expectedCode`/`messageField` 业务码核验；`itemsPath` 与字段映射均支持多候选点路径回落；支持 `plainTextBody: true` 原始正文模式；支持 `costPath`/`creditsPath` 成本提取。
  - 错误分类映射：`authStatusCodes`、`rateLimitStatusCodes`、`quotaStatusCodes` 将上游响应映射为统一故障类（`auth`、`rate_limit`、`quota`、`upstream`），驱动宿主多 Key 轮换与跨进程阶梯冷却。

## 四、可执行插件 stdio NDJSON 协议

宿主启动插件进程并独占 `stdin`/`stdout`（插件诊断日志仅允许写 `stderr`）：

1. **握手**：宿主发送 `{"protocolVersion":1,"type":"hello","pluginId":"...","hostVersion":"...","dataDir":"..."}`；插件必须在握手超时内回应 `{"protocolVersion":1,"type":"ready","pluginId":"...","version":"..."}`，任一字段不匹配立即强杀。
2. **业务调用**：宿主发送 `type` 为 `"search"`、`"extract"` 或 `"health"` 的消息（携带 `requestId` 与 `payload`，API Key 仅通过 `stdin` 载荷下发，严禁拼接命令行参数）；插件回传 `type: "result"`（携带 `ok`、`result` 或结构化 `error`）。
3. **取消与停机**：超时或调用方取消时宿主发送 `cancel`；结束会话发送 `stop`，超过 `stopTimeoutMs` 强制终止进程。

## 五、商店静态索引契约（`registry/index.json`）

官方独立插件仓库单仓自托管插件源码、静态索引与插件 Release 成品：

- 消费端一次 O(1) 直读静态索引 JSON（支持 HTTP/HTTPS 与本地文件路径），严禁扫描 Release API 兜底。
- 每个版本条目必须声明 `version`（SemVer）、`protocolVersion`、`publishedAt`（RFC 3339 UTC）与 `artifacts`（每项含 `os`、`arch`、`url`、`sha256`、`size`、`format`）。
- 安装与更新流水线强制执行：**逐字节验证大小与 SHA-256 → 防 ZipSlip 解压至隔离暂存目录 → 校验清单与探针（声明式校验规则，可执行插件实跑 `hello`/`ready`/`stop`）→ 备份旧版并原子切换（失败自动回滚）**。
