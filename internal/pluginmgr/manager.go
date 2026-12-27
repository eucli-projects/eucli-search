package pluginmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"eucli-search/internal/datadir"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/pluginexec"
	"eucli-search/internal/protocol"
)

const (
	defaultFetchBudget = 30 * time.Second
	defaultProbeBudget = 8 * time.Second
	maxGuideFileBytes  = 512 * 1024
)

// InstalledPlugin represents a verified, activated plugin on disk.
type InstalledPlugin struct {
	Manifest  protocol.Manifest         `json:"manifest"`
	Spec      *protocol.DeclarativeSpec `json:"-"`
	Dir       string                    `json:"dir"`
	DataDir   string                    `json:"dataDir"`
	HasGuide  bool                      `json:"hasGuide"`
	GuidePath string                    `json:"-"`
}

// InstallRequest describes installing or upgrading one plugin from a static store index.
type InstallRequest struct {
	Source   string
	PluginID string
	Version  string
	DryRun   bool
}

// Manager handles static store catalog queries, verified downloads, staging probes, and atomic activation.
type Manager struct {
	dir         datadir.Resolved
	hostVersion string
	client      *http.Client
}

// New creates a plugin manager bound to the resolved portable data directory.
func New(dir datadir.Resolved, hostVersion string, client *http.Client) *Manager {
	if client == nil {
		client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	}
	return &Manager{dir: dir, hostVersion: hostVersion, client: client}
}

// FetchIndex loads and strictly validates the static registry index from an HTTP(S) URL or local file path.
func (m *Manager) FetchIndex(ctx context.Context, source string) (protocol.RegistryIndex, error) {
	raw, err := m.readSourceBytes(ctx, source)
	if err != nil {
		return protocol.RegistryIndex{}, exitcode.SourceErr("REGISTRY_FETCH_FAILED", fmt.Sprintf("读取插件商店索引失败: %v", err), err)
	}
	var idx protocol.RegistryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return protocol.RegistryIndex{}, exitcode.SourceErr("REGISTRY_INVALID", fmt.Sprintf("插件商店索引 JSON 解析失败: %v", err), err)
	}
	if err := idx.Validate(); err != nil {
		return protocol.RegistryIndex{}, exitcode.SourceErr("REGISTRY_INVALID", err.Error(), err)
	}
	return idx, nil
}

// ListInstalled discovers all validly installed plugins sorted by ID.
func (m *Manager) ListInstalled() ([]InstalledPlugin, error) {
	entries, err := os.ReadDir(m.dir.PluginsRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return []InstalledPlugin{}, nil
		}
		return nil, exitcode.ConfigErr("PLUGINS_READ_FAILED", fmt.Sprintf("读取已安装插件目录失败: %v", err), err)
	}
	out := make([]InstalledPlugin, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		inst, loadErr := m.loadPluginFromDir(filepath.Join(m.dir.PluginsRoot(), entry.Name()), entry.Name())
		if loadErr != nil {
			continue
		}
		out = append(out, inst)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out, nil
}

// Get loads a single installed plugin by ID.
func (m *Manager) Get(pluginID string) (InstalledPlugin, error) {
	cleanID := strings.ToLower(strings.TrimSpace(pluginID))
	if err := protocol.ValidatePluginID(cleanID); err != nil {
		return InstalledPlugin{}, exitcode.InvalidArg(err.Error())
	}
	dir := m.dir.PluginDir(cleanID)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return InstalledPlugin{}, exitcode.NotFoundErr("PLUGIN_NOT_FOUND", fmt.Sprintf("插件 %q 尚未安装", cleanID))
		}
		return InstalledPlugin{}, exitcode.ConfigErr("PLUGIN_READ_FAILED", err.Error(), err)
	}
	return m.loadPluginFromDir(dir, cleanID)
}

// ReadGuide loads the bundled narrative guide Markdown of an installed plugin.
func (m *Manager) ReadGuide(pluginID string) (InstalledPlugin, string, error) {
	inst, err := m.Get(pluginID)
	if err != nil {
		return InstalledPlugin{}, "", err
	}
	if !inst.HasGuide || inst.GuidePath == "" {
		return inst, "", exitcode.NotFoundErr("PLUGIN_GUIDE_NOT_FOUND", fmt.Sprintf("插件 %q 未附带离线实战指南", inst.Manifest.ID))
	}
	raw, err := os.ReadFile(inst.GuidePath)
	if err != nil {
		return inst, "", exitcode.ConfigErr("PLUGIN_GUIDE_READ_FAILED", fmt.Sprintf("读取插件 %q 指南失败: %v", inst.Manifest.ID, err), err)
	}
	if len(raw) > maxGuideFileBytes {
		return inst, "", exitcode.ConfigErr("PLUGIN_GUIDE_TOO_LARGE", fmt.Sprintf("插件 %q 指南体积超过上限", inst.Manifest.ID), nil)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	return inst, strings.TrimSpace(text) + "\n", nil
}

// ExecutorFor builds a runnable Executor for an installed plugin.
func (m *Manager) ExecutorFor(inst InstalledPlugin) (pluginexec.Executor, error) {
	if inst.Manifest.Kind == protocol.KindDeclarative {
		if inst.Spec == nil {
			return nil, exitcode.ConfigErr("PLUGIN_SPEC_MISSING", fmt.Sprintf("声明式插件 %q 缺少 spec.json", inst.Manifest.ID), nil)
		}
		return pluginexec.NewDeclarative(inst.Manifest, *inst.Spec, m.client), nil
	}
	return pluginexec.NewExecutable(inst.Manifest, inst.Dir, inst.DataDir, m.hostVersion), nil
}

// Install downloads, SHA-256 verifies, stages, probes, and atomically activates a plugin from the store index.
func (m *Manager) Install(ctx context.Context, req InstallRequest) (InstalledPlugin, error) {
	cleanID := strings.ToLower(strings.TrimSpace(req.PluginID))
	if err := protocol.ValidatePluginID(cleanID); err != nil {
		return InstalledPlugin{}, exitcode.InvalidArg(err.Error())
	}
	idx, err := m.FetchIndex(ctx, req.Source)
	if err != nil {
		return InstalledPlugin{}, err
	}
	entry, ok := findRegistryEntry(idx, cleanID)
	if !ok {
		return InstalledPlugin{}, exitcode.NotFoundErr("PLUGIN_NOT_IN_REGISTRY", fmt.Sprintf("商店索引中不存在插件 %q", cleanID))
	}
	targetVer := strings.TrimSpace(req.Version)
	if targetVer == "" {
		targetVer = entry.LatestVersion
	}
	verSpec, ok := findRegistryVersion(entry, targetVer)
	if !ok {
		return InstalledPlugin{}, exitcode.NotFoundErr("PLUGIN_VERSION_NOT_FOUND", fmt.Sprintf("插件 %q 不存在版本 %q", cleanID, targetVer))
	}
	if verSpec.ProtocolVersion != protocol.VersionV1 {
		return InstalledPlugin{}, exitcode.SourceErr("PROTOCOL_INCOMPATIBLE", fmt.Sprintf("插件 %q@%s 协议版本 %d 不受支持", cleanID, verSpec.Version, verSpec.ProtocolVersion), nil)
	}
	if err := verSpec.CLICompatibility.Check(m.hostVersion); err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("CLI_INCOMPATIBLE", err.Error(), err)
	}
	artifact, ok := selectArtifact(verSpec.Artifacts, runtime.GOOS, runtime.GOARCH)
	if !ok {
		return InstalledPlugin{}, exitcode.SourceErr("PLATFORM_UNSUPPORTED", fmt.Sprintf("插件 %q@%s 未提供 %s/%s 产物", cleanID, verSpec.Version, runtime.GOOS, runtime.GOARCH), nil)
	}

	artifactSource := resolveArtifactRef(req.Source, artifact.URL)
	zipBytes, err := m.readSourceBytes(ctx, artifactSource)
	if err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("ARTIFACT_FETCH_FAILED", fmt.Sprintf("下载插件包失败: %v", err), err)
	}
	if err := verifyArchiveIntegrity(zipBytes, artifact.Size, artifact.SHA256); err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("CHECKSUM_MISMATCH", err.Error(), err)
	}
	return m.stageVerifyAndActivate(ctx, zipBytes, cleanID, verSpec.Version, req.DryRun)
}

// ImportZip verifies and activates a local offline plugin ZIP archive.
func (m *Manager) ImportZip(ctx context.Context, zipPath string, dryRun bool) (InstalledPlugin, error) {
	raw, err := os.ReadFile(zipPath)
	if err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("IMPORT_READ_FAILED", fmt.Sprintf("读取本地插件包失败: %v", err), err)
	}
	if int64(len(raw)) > maxArchiveBytes {
		return InstalledPlugin{}, exitcode.SourceErr("IMPORT_TOO_LARGE", "本地插件包超过最大体积上限", nil)
	}
	return m.stageVerifyAndActivate(ctx, raw, "", "", dryRun)
}

// Remove uninstalls an installed plugin directory cleanly under write lock.
func (m *Manager) Remove(pluginID string) error {
	cleanID := strings.ToLower(strings.TrimSpace(pluginID))
	if err := protocol.ValidatePluginID(cleanID); err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	return m.dir.WithWriteLock(func() error {
		target := m.dir.PluginDir(cleanID)
		if _, err := os.Stat(target); err != nil {
			if os.IsNotExist(err) {
				return exitcode.NotFoundErr("PLUGIN_NOT_FOUND", fmt.Sprintf("插件 %q 尚未安装", cleanID))
			}
			return exitcode.ConfigErr("PLUGIN_REMOVE_FAILED", err.Error(), err)
		}
		if err := os.RemoveAll(target); err != nil {
			return exitcode.InternalErr(fmt.Sprintf("移除插件 %q 目录失败", cleanID), err)
		}
		return nil
	})
}

func (m *Manager) stageVerifyAndActivate(ctx context.Context, zipBytes []byte, expectedID, expectedVer string, dryRun bool) (InstalledPlugin, error) {
	if err := m.dir.EnsureDir(); err != nil {
		return InstalledPlugin{}, err
	}
	if err := os.MkdirAll(m.dir.PluginStagingRoot(), 0o755); err != nil {
		return InstalledPlugin{}, exitcode.InternalErr("创建插件暂存目录失败", err)
	}
	stageDir, err := os.MkdirTemp(m.dir.PluginStagingRoot(), "stage-*")
	if err != nil {
		return InstalledPlugin{}, exitcode.InternalErr("创建插件隔离暂存区失败", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	if err := extractZipSafely(zipBytes, stageDir); err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("ARCHIVE_INVALID", err.Error(), err)
	}
	staged, err := m.loadPluginFromDir(stageDir, expectedID)
	if err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("PLUGIN_INVALID", err.Error(), err)
	}
	if expectedVer != "" && staged.Manifest.Version != expectedVer {
		return InstalledPlugin{}, exitcode.SourceErr("VERSION_MISMATCH", fmt.Sprintf("插件清单版本 %q 与目标版本 %q 不一致", staged.Manifest.Version, expectedVer), nil)
	}
	if err := staged.Manifest.CLICompatibility.Check(m.hostVersion); err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("CLI_INCOMPATIBLE", err.Error(), err)
	}

	probeDataDir := filepath.Join(stageDir, ".probe-data")
	staged.DataDir = probeDataDir
	exec, err := m.ExecutorFor(staged)
	if err != nil {
		return InstalledPlugin{}, err
	}
	if err := exec.Probe(ctx, defaultProbeBudget); err != nil {
		return InstalledPlugin{}, exitcode.SourceErr("PLUGIN_PROBE_FAILED", fmt.Sprintf("插件 %q 预检探针失败: %v", staged.Manifest.ID, err), err)
	}
	_ = os.RemoveAll(probeDataDir)

	finalDir := m.dir.PluginDir(staged.Manifest.ID)
	finalDataDir := m.dir.PluginDataDir(staged.Manifest.ID)
	if dryRun {
		staged.Dir = finalDir
		staged.DataDir = finalDataDir
		return staged, nil
	}

	if err := m.atomicSwitchPlugin(stageDir, finalDir, staged.Manifest.ID); err != nil {
		return InstalledPlugin{}, err
	}
	return m.loadPluginFromDir(finalDir, staged.Manifest.ID)
}

func (m *Manager) atomicSwitchPlugin(stageDir, targetDir, pluginID string) error {
	return m.dir.WithWriteLock(func() error {
		if err := os.MkdirAll(m.dir.PluginsRoot(), 0o755); err != nil {
			return exitcode.InternalErr("创建插件根目录失败", err)
		}
		if err := os.MkdirAll(m.dir.PluginBackupRoot(), 0o755); err != nil {
			return exitcode.InternalErr("创建插件备份目录失败", err)
		}
		backupDir := filepath.Join(m.dir.PluginBackupRoot(), fmt.Sprintf("%s-%d", pluginID, time.Now().UnixNano()))
		hadPrev := false
		if _, err := os.Stat(targetDir); err == nil {
			if err := os.Rename(targetDir, backupDir); err != nil {
				return exitcode.InternalErr(fmt.Sprintf("备份旧版插件 %q 失败", pluginID), err)
			}
			hadPrev = true
		}
		if err := os.Rename(stageDir, targetDir); err != nil {
			if hadPrev {
				_ = os.Rename(backupDir, targetDir)
			}
			return exitcode.InternalErr(fmt.Sprintf("原子切换插件 %q 失败（已回滚旧版）", pluginID), err)
		}
		if hadPrev {
			_ = os.RemoveAll(backupDir)
		}
		return nil
	})
}

func (m *Manager) loadPluginFromDir(dir, expectedID string) (InstalledPlugin, error) {
	rawManifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return InstalledPlugin{}, fmt.Errorf("缺少 manifest.json: %w", err)
	}
	var manifest protocol.Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return InstalledPlugin{}, fmt.Errorf("解析 manifest.json 失败: %w", err)
	}
	if err := manifest.Validate(); err != nil {
		return InstalledPlugin{}, err
	}
	if expectedID != "" && manifest.ID != expectedID {
		return InstalledPlugin{}, fmt.Errorf("插件清单 ID %q 与期望 ID %q 不一致", manifest.ID, expectedID)
	}
	inst := InstalledPlugin{
		Manifest: manifest,
		Dir:      dir,
		DataDir:  m.dir.PluginDataDir(manifest.ID),
	}
	if manifest.Kind == protocol.KindDeclarative {
		rawSpec, err := os.ReadFile(filepath.Join(dir, "spec.json"))
		if err != nil {
			return InstalledPlugin{}, fmt.Errorf("声明式插件 %q 缺少 spec.json: %w", manifest.ID, err)
		}
		var spec protocol.DeclarativeSpec
		if err := json.Unmarshal(rawSpec, &spec); err != nil {
			return InstalledPlugin{}, fmt.Errorf("声明式插件 %q 的 spec.json 解析失败: %w", manifest.ID, err)
		}
		if err := spec.Validate(manifest); err != nil {
			return InstalledPlugin{}, err
		}
		inst.Spec = &spec
	}
	if guideRel := strings.TrimSpace(manifest.Guide); guideRel != "" {
		guideFull, err := resolvePluginGuidePath(dir, guideRel, manifest.ID)
		if err != nil {
			return InstalledPlugin{}, err
		}
		inst.HasGuide = true
		inst.GuidePath = guideFull
	}
	return inst, nil
}

func resolvePluginGuidePath(pluginDir, guideRel, pluginID string) (string, error) {
	if err := protocol.ValidateSafeRelativePath(guideRel); err != nil {
		return "", fmt.Errorf("插件 %q 的 guide 路径非法: %w", pluginID, err)
	}
	full := filepath.Join(pluginDir, filepath.FromSlash(guideRel))
	info, err := os.Lstat(full)
	if err != nil {
		return "", fmt.Errorf("插件 %q 声明了 guide %q 但文件缺失: %w", pluginID, guideRel, err)
	}
	if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("插件 %q 的 guide %q 必须是普通文件", pluginID, guideRel)
	}
	if info.Size() == 0 || info.Size() > maxGuideFileBytes {
		return "", fmt.Errorf("插件 %q 的 guide %q 体积非法（%d 字节）", pluginID, guideRel, info.Size())
	}
	return full, nil
}

func (m *Manager) readSourceBytes(ctx context.Context, source string) ([]byte, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return nil, fmt.Errorf("插件源地址不能为空")
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		reqCtx, cancel := context.WithTimeout(ctx, defaultFetchBudget)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, trimmed, nil)
		if err != nil {
			return nil, err
		}
		resp, err := m.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchiveBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxArchiveBytes {
			return nil, fmt.Errorf("远端响应体积超过上限")
		}
		return data, nil
	}
	if strings.HasPrefix(trimmed, "file://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil, err
		}
		trimmed = filepath.FromSlash(u.Path)
	}
	return os.ReadFile(trimmed)
}

func findRegistryEntry(idx protocol.RegistryIndex, id string) (protocol.RegistryEntry, bool) {
	for _, e := range idx.Plugins {
		if e.ID == id {
			return e, true
		}
	}
	return protocol.RegistryEntry{}, false
}

func findRegistryVersion(entry protocol.RegistryEntry, ver string) (protocol.RegistryVersion, bool) {
	for _, v := range entry.Versions {
		if v.Version == ver {
			return v, true
		}
	}
	return protocol.RegistryVersion{}, false
}

func selectArtifact(artifacts []protocol.RegistryArtifact, goos, goarch string) (protocol.RegistryArtifact, bool) {
	for _, a := range artifacts {
		if a.OS == goos && a.Arch == goarch {
			return a, true
		}
	}
	for _, a := range artifacts {
		if a.OS == "any" && a.Arch == "any" {
			return a, true
		}
	}
	return protocol.RegistryArtifact{}, false
}

func resolveArtifactRef(indexSource, artifactURL string) string {
	cleanArt := strings.TrimSpace(artifactURL)
	if strings.HasPrefix(cleanArt, "http://") || strings.HasPrefix(cleanArt, "https://") || filepath.IsAbs(cleanArt) {
		return cleanArt
	}
	if strings.HasPrefix(indexSource, "http://") || strings.HasPrefix(indexSource, "https://") {
		base, err := url.Parse(indexSource)
		if err != nil {
			return cleanArt
		}
		rel, err := url.Parse(cleanArt)
		if err != nil {
			return cleanArt
		}
		return base.ResolveReference(rel).String()
	}
	return filepath.Join(filepath.Dir(indexSource), filepath.FromSlash(cleanArt))
}
