> 归属：[文档总索引](README.md)

# 配置、搜索与安全写操作

## 便携数据目录优先级

`esearch` 绝不污染当前工作目录（CWD），数据目录严格按以下优先级确定且非法值立即快速失败：

1. 全局参数 `--data-dir <DIR>`
2. 环境变量 `ESEARCH_DATA_DIR`
3. 默认便携数据目录：`<可执行文件所在目录>/esearch-data/`

目录下统一存放便携配置、跨进程冷却态、已安装插件目录与插件私有运行数据目录。

## 供应商凭据与安全脱敏

- 环境变量优先于便携配置文件；支持以逗号分隔配置多把 API Key 实现同供应商自动轮换。
- 通过 `esearch config provider-set <id> --api-key-file -` 经 `stdin` 安全写入凭据，避免密钥残留于 Shell 历史。
- `config show` 始终掩码显示 Key；任何运行期错误消息、尝试记录与诊断输出均经全量脱敏，不泄露任何明文密钥。

## 人机双模输出与语义退出码

- 默认输出精炼人类文本；传入 `--json` 输出稳定 JSON 信封（`{"ok": true, "data": ...}` 或 `{"ok": false, "error": ...}`），配合 `--compact` 可进一步压缩 Agent 上下文 Token 占用。
- 语义化退出码：`0` 成功、`1` 内部错误、`2` 参数非法、`3` 配置或数据目录异常、`4` 外部源或上游搜索全部不可用、`5` 目标资源不存在、`6` 乐观锁版本冲突。

## 查阅插件两级说明书与定向专属传参

所有已安装插件共享完全统一的命令入口与输出格式，主程序负责统一渲染排版与入参预检：

- **查参数速查表（`help`）**：运行 `esearch plugin help <插件ID>`（支持 `--json`），统一列出该插件支持的通用 CLI 参数与专属选项表（名称、类型、作用域、枚举值、默认值与用途）。
- **读插件实战指南（`guide`）**：运行 `esearch guide` 同时展示主程序内嵌指南与已安装插件指南目录；运行 `esearch guide plugin:<插件ID>`（或 `esearch plugin guide <插件ID>`）阅读对应插件的场景与避坑指南。
- **定向专属参数（并发防串味）**：单次搜索传 `--option <插件ID>.<选项名>=<值>` 仅投递给目标插件，并在发网前按插件声明的类型/枚举做快速失败校验；持久化配置通过 `esearch config provider-set <插件ID> --option <选项名>=<值>` 写入。

## 写操作保护与防转义通道

- 配置写入命令支持 `--expected-version <N>` 乐观锁与 `--dry-run` 预演；插件安装/更新支持 `--dry-run` 离线校验与失败自动回滚。
- 含引号、换行或特殊符号的长查询、URL、备注与密钥均支持 `--query-file`、`--url-file`、`--note-file`、`--api-key-file` 传入文件路径或 `-`（标准输入）。

## 自定义调度策略与默认供应商顺位

- 运行 `esearch strategy list` 查看内置算法与已定义策略；使用 `esearch strategy set <名称> --algorithm <算法> --providers <顺位>` 编排命名策略，并通过 `esearch strategy default <名称>` 设为全局默认或 `esearch strategy bind <模式> <名称>` 绑定到特定模式。
- 完整原理、四层优先级、配置范例与跨调用轮询游标说明请运行 `esearch guide dispatch`（或翻阅 [调度策略体系与自定义编排指南](dispatch.md)）。
