package cli

import (
	"fmt"
	"io"

	euclisearch "eucli-search"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/identity"
)

func printRootHelp(w io.Writer) {
	_, _ = fmt.Fprintf(w, `%s %s - %s

用法:
  %s [全局选项] <子命令> [参数...]

子命令:
  search    执行多供应商网络搜索（自动模式路由 / RRF 并发融合 / 顺序降级）
  extract   提取目标网页正文（本地免费直抓优先，支持降级至提取插件）
  plugin    管理供应商插件（list / catalog / info / install / update / remove / enable / disable / import）
  strategy  管理自定义调度策略、默认策略、模式绑定与轮询游标（list / show / set / remove / default / bind / unbind / cursors）
  config    管理便携配置与供应商凭据（show / set / reset / provider-set / provider-unset）
  cooldown  查看或清理供应商冷却状态（list / clear）
  doctor    检查已安装插件清单、密钥配置与上游连通性（--live）
  modes     查看权威搜索模式注册表与当前插件覆盖矩阵
  guide     阅读离线内嵌多主题体系指南（无参数列目录 / <主题名> / all）
  version   输出语义化版本号
  help      查看根帮助或子命令帮助

全局选项:
  --data-dir <DIR>   显式覆盖便携数据目录（优先级高于 %s 与默认便携目录）
  --json             以稳定 JSON 信封输出结果
  -v, --version      输出版本号
  -h, --help         显示帮助信息

退出码:
  0  成功
  1  内部/通用错误
  2  参数或校验错误
  3  配置或数据目录非法
  4  外部源、网络或搜索全部失败
  5  目标插件、版本或主题不存在
  6  并发版本冲突或锁超时
`, identity.BinName, euclisearch.Version(), identity.Summary, identity.BinName, identity.DataDirEnvVar)
}

func printSubcommandHelp(w io.Writer, sub string) error {
	switch sub {
	case "search":
		_, _ = fmt.Fprintf(w, `%s search - 多供应商网络搜索

用法:
  %s search [QUERY] [选项...]

常用选项:
  -q, --query <TEXT>          搜索查询文本
  --query-file <PATH|->       从文件或 stdin 读取查询（避开 Shell 转义）
  -m, --mode <MODE>           auto | general | news | academic | scholar | community | extract | deep
  -p, --providers <IDS>       强制指定供应商列表（逗号分隔，不越权消耗其他引擎）
  --strategy <NAME>           内置算法（fused | chain | race | round-robin | single）或自定义策略预设名
  --sources <N>               并发融合使用的引擎数量
  -n, --max-results <N>       返回最大结果条数
  --time-range <RANGE>        时间范围（day | week | month | year）
  --start-date / --end-date   起止日期（YYYY-MM-DD）
  --lang / --zone / --country 语言、区域或国家过滤
  --domain / --tag            垂直领域与能力标签（如 AnySearch）
  --search-depth / --topic    搜索深度与主题（如 Tavily）
  --option <KEY=VAL>          传递供应商扩展选项（支持 <插件ID>.<键>=<值> 定向防串味，可重复；可用项见 plugin help）
  --include-content           请求并输出较长正文
  --include-answer            请求直接回答（如支持）
  --max-output <CHARS>        最大输出字符预算
  --timeout <MS>              单次尝试超时（毫秒）
  --deadline <MS>             全链路墙钟总预算（毫秒）
  --no-top-up                 关闭链式模式残缺结果自动补量
  --compact                   输出精简省 Token 的结果结构
  --allow-private-network     允许访问本地/私有网段（默认拦截）
`, identity.BinName, identity.BinName)
		return nil
	case "extract":
		_, _ = fmt.Fprintf(w, `%s extract - 单页网页正文提取

用法:
  %s extract [URL] [--url-file <PATH|->] [-p <IDS>] [--max-output <CHARS>] [--timeout <MS>] [--deadline <MS>] [--allow-private-network]
`, identity.BinName, identity.BinName)
		return nil
	case "plugin":
		_, _ = fmt.Fprintf(w, `%s plugin - 管理外部供应商插件

用法:
  %s plugin list
  %s plugin catalog [--source <URL|PATH>]
  %s plugin info <PLUGIN_ID>
  %s plugin help <PLUGIN_ID>
  %s plugin guide <PLUGIN_ID>
  %s plugin install <PLUGIN_ID> [--version <VER>] [--source <URL|PATH>] [--dry-run]
  %s plugin update [<PLUGIN_ID>|--all] [--source <URL|PATH>] [--dry-run]
  %s plugin import <ZIP_PATH> [--dry-run]
  %s plugin enable <PLUGIN_ID>
  %s plugin disable <PLUGIN_ID>
  %s plugin remove <PLUGIN_ID>
`, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName)
		return nil
	case "strategy":
		_, _ = fmt.Fprintf(w, `%s strategy - 管理自定义调度策略与轮询游标

用法:
  %s strategy [list]
  %s strategy show <NAME>
  %s strategy set <NAME> --algorithm <fused|chain|race|round-robin|single>
                  [--providers <ID1,ID2,...>] [--strict[=true|false]] [--sources <N>]
                  [--desc <TEXT>] [--expected-version <N>] [--dry-run]
  %s strategy remove <NAME> [--force] [--expected-version <N>] [--dry-run]
  %s strategy default [<NAME> | --clear] [--expected-version <N>] [--dry-run]
  %s strategy bind <MODE> <NAME> [--expected-version <N>] [--dry-run]
  %s strategy unbind <MODE> [--expected-version <N>] [--dry-run]
  %s strategy cursors [--reset [<NAME>]]

完整教程与配置范例请运行: %s guide dispatch
`, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName)
		return nil
	case "config":
		_, _ = fmt.Fprintf(w, `%s config - 管理便携配置与供应商凭据

用法:
  %s config [show]
  %s config set [--log-level debug|info|warn|error] [--note <TEXT> | --note-file <PATH|->]
                [--registry-source <URL|PATH>] [--default-mode <MODE>] [--default-strategy <STRATEGY>]
                [--default-sources <N>] [--default-max-results <N>] [--default-max-output <N>]
                [--expected-version <N>] [--dry-run]
  %s config provider-set <PLUGIN_ID> [--api-key <KEYS> | --api-key-file <PATH|->]
                         [--base-url <URL>] [--enabled true|false] [--option <KEY=VAL>]
                         [--expected-version <N>] [--dry-run]
  %s config provider-unset <PLUGIN_ID> [--expected-version <N>] [--dry-run]
  %s config reset [--expected-version <N>] [--dry-run]
`, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName)
		return nil
	case "cooldown":
		_, _ = fmt.Fprintf(w, `%s cooldown - 查看与清理供应商冷却状态

用法:
  %s cooldown [list]
  %s cooldown clear [<PLUGIN_ID>]
`, identity.BinName, identity.BinName, identity.BinName)
		return nil
	case "doctor":
		_, _ = fmt.Fprintf(w, `%s doctor - 检查已安装插件健康状态与密钥配置

用法:
  %s doctor [--live] [-p <IDS>] [--timeout <MS>]
`, identity.BinName, identity.BinName)
		return nil
	case "modes":
		_, _ = fmt.Fprintf(w, `%s modes - 展示权威搜索模式表与当前已安装插件的覆盖矩阵

用法:
  %s modes [--json]
`, identity.BinName, identity.BinName)
		return nil
	case "guide":
		_, _ = fmt.Fprintf(w, `%s guide - 阅读离线内嵌主程序指南与已安装插件实战指南

用法:
  %s guide                 列出主程序内嵌指南与全部已安装插件实战指南目录
  %s guide <主题名>        阅读主程序指定指南主题（overview | usage | dispatch | protocol）
  %s guide plugin:<ID>     阅读指定已安装插件的实战指南（等价于 plugin guide <ID>）
  %s guide all             顺序输出全部主程序内嵌指南主题
`, identity.BinName, identity.BinName, identity.BinName, identity.BinName, identity.BinName)
		return nil
	case "version":
		_, _ = fmt.Fprintf(w, "%s version - 输出来自 version.json 的唯一语义化版本号\n", identity.BinName)
		return nil
	case "help":
		_, _ = fmt.Fprintf(w, "%s help [search|extract|plugin|strategy|config|cooldown|doctor|modes|guide|version|help] - 查看帮助\n", identity.BinName)
		return nil
	default:
		return exitcode.InvalidArg(fmt.Sprintf("未知帮助主题 %q", sub))
	}
}
