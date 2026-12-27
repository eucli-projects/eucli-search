package datadir

import (
	"path/filepath"

	"eucli-search/internal/identity"
)

// ConfigPath returns the canonical portable config.json path.
func (r Resolved) ConfigPath() string {
	return filepath.Join(r.Path, identity.ConfigFileName)
}

// CooldownsPath returns the canonical shared cooldown state path.
func (r Resolved) CooldownsPath() string {
	return filepath.Join(r.Path, identity.CooldownsFileName)
}

// DispatchStatePath returns the canonical O(1) bounded round-robin cursor state path.
func (r Resolved) DispatchStatePath() string {
	return filepath.Join(r.Path, identity.DispatchStateFileName)
}

// PluginsRoot returns the installed plugins root directory.
func (r Resolved) PluginsRoot() string {
	return filepath.Join(r.Path, identity.PluginsDirName)
}

// PluginDir returns the installation directory for a validated plugin ID.
func (r Resolved) PluginDir(pluginID string) string {
	return filepath.Join(r.PluginsRoot(), pluginID)
}

// PluginStagingRoot returns the isolated staging root used during install/update probes.
func (r Resolved) PluginStagingRoot() string {
	return filepath.Join(r.PluginsRoot(), ".staging")
}

// PluginBackupRoot returns the rollback backup root used during atomic version switches.
func (r Resolved) PluginBackupRoot() string {
	return filepath.Join(r.PluginsRoot(), ".backup")
}

// PluginDataDir returns the isolated runtime data directory for a validated plugin ID.
func (r Resolved) PluginDataDir(pluginID string) string {
	return filepath.Join(r.Path, identity.PluginDataDirName, pluginID)
}
