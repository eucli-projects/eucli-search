package identity

// Single source of truth for CLI naming, portable storage identifiers, and default plugin registry.
const (
	BinName               = "esearch"
	Summary               = "插件化多供应商 AI 搜索 CLI（零内置供应商，双模插件协议、并发融合与故障转移）"
	DataDirSubfolder      = "esearch-data"
	DataDirEnvVar         = "ESEARCH_DATA_DIR"
	LockFileName          = ".esearch.lock"
	ConfigFileName        = "config.json"
	CooldownsFileName     = "cooldowns.json"
	DispatchStateFileName = "dispatch-state.json"
	PluginsDirName        = "plugins"
	PluginDataDirName     = "plugin-data"
	DefaultRegistrySource = "https://raw.githubusercontent.com/eucli-projects/eucli-search-plugins/main/registry/index.json"
	ProtocolVersion       = 1
)
