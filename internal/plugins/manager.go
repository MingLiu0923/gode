package plugins

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"gode/internal/secrets"
	"gode/pkg/godeplugin"
)

// ConfigProvider supplies dynamic workspace/app context and plugin settings to Manager.
type ConfigProvider interface {
	GodeVersion() string
	Locale() string
	WorkspaceRoots() []string
	PluginEnabled(pluginID string) bool
	PluginConfig(pluginID string) map[string]string
	PluginSecretRefs(pluginID string) map[string]string
}

// SidebarContribution pairs a plugin ID with one contributed sidebar view.
type SidebarContribution struct {
	PluginID string
	View     godeplugin.SidebarViewContribution
}

// CommandEntry pairs a plugin ID with one contributed Command Palette entry.
type CommandEntry struct {
	PluginID string
	Command  godeplugin.CommandContribution
}

// StatusBarEntry pairs a plugin ID with its current status pill info.
type StatusBarEntry struct {
	PluginID   string
	ID         string
	Label      string
	StatusText string
	Connected  bool
	State      InstanceState
}

// PluginSnapshot is a read-only summary used by Settings / Marketplace UI.
type PluginSnapshot struct {
	Manifest   godeplugin.Manifest
	Dir        string
	Source     PluginSource
	Enabled    bool
	State      InstanceState
	LastError  string
	StatusText string
	Connected  bool
}

// Manager discovers, supervises, and routes requests across installed Gode plugins.
type Manager struct {
	reloadMu       sync.Mutex
	mu             sync.RWMutex
	closed         atomic.Bool
	catalogVersion atomic.Uint64
	userDir        string
	devDirs        []string
	bundledDirs    []string
	assets         *AssetCache
	cfgProvider    ConfigProvider
	onNotify       func(pluginID string, n godeplugin.HostNotifyParams)
	onPersistState func(pluginID string, st godeplugin.HostPersistStateParams)
	onChange       func()
	instances      map[string]*Instance
	grantedPerms   map[string][]string // from installed.json for SourceInstalled plugins
	order          []string
	toolIndex      map[string]string // mcp tool name -> plugin ID
	toolDefs       []godeplugin.MCPToolDef
	toolIndexGen   int
}

// ManagerOptions configures plugin discovery directories and callbacks.
type ManagerOptions struct {
	UserPluginsDir string
	DevDirs        []string
	BundledDirs    []string
	AssetCacheDir  string
	ConfigProvider ConfigProvider
	OnNotify       func(pluginID string, n godeplugin.HostNotifyParams)
	OnPersistState func(pluginID string, st godeplugin.HostPersistStateParams)
	OnChange       func()
}

// DefaultUserPluginsDir returns ~/.config/gode/plugins.
func DefaultUserPluginsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "gode", "plugins")
}

// DefaultAssetCacheDir returns ~/.config/gode/cache/plugins.
func DefaultAssetCacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "gode", "cache", "plugins")
}

// DefaultBundledPluginDirs returns candidate directories where bundled or locally-built
// official plugins may live relative to the executable or working directory.
func DefaultBundledPluginDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" {
			return
		}
		abs, err := filepath.Abs(d)
		if err != nil || seen[abs] {
			return
		}
		seen[abs] = true
		dirs = append(dirs, abs)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		// macOS .app bundle: Contents/MacOS/gode -> Contents/Resources/plugins
		add(filepath.Join(exeDir, "..", "Resources", "plugins"))
		// Linux / Windows portable layout: <dir>/plugins
		add(filepath.Join(exeDir, "plugins"))
	}
	if cwd, err := os.Getwd(); err == nil {
		add(filepath.Join(cwd, "build", "plugins"))
	}
	return dirs
}

// NewManager initializes a Manager and performs initial plugin discovery.
func NewManager(opts ManagerOptions) *Manager {
	if opts.UserPluginsDir == "" {
		opts.UserPluginsDir = DefaultUserPluginsDir()
	}
	if opts.AssetCacheDir == "" {
		opts.AssetCacheDir = DefaultAssetCacheDir()
	}
	m := &Manager{
		userDir:        opts.UserPluginsDir,
		devDirs:        append([]string(nil), opts.DevDirs...),
		bundledDirs:    append([]string(nil), opts.BundledDirs...),
		assets:         NewAssetCache(opts.AssetCacheDir),
		cfgProvider:    opts.ConfigProvider,
		onNotify:       opts.OnNotify,
		onPersistState: opts.OnPersistState,
		onChange:       opts.OnChange,
		instances:      make(map[string]*Instance),
		toolIndex:      make(map[string]string),
	}
	m.Reload()
	return m
}

// UserPluginsDir returns the directory where marketplace plugins are installed.
func (m *Manager) UserPluginsDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.userDir
}

// SetDevDirs updates local development plugin directories and rescans.
func (m *Manager) SetDevDirs(dirs []string) {
	m.mu.Lock()
	m.devDirs = append([]string(nil), dirs...)
	m.mu.Unlock()
	m.Reload()
}

// Reload rescans plugin directories in priority order (installed > dev > bundled),
// keeping already-running unchanged plugins alive while adding/removing changed ones.
func (m *Manager) Reload() {
	if m.closed.Load() {
		return
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	if m.closed.Load() {
		return
	}

	type discovered struct {
		manifest godeplugin.Manifest
		dir      string
		source   PluginSource
	}
	found := map[string]discovered{}

	scanRoot := func(root string, src PluginSource) {
		if strings.TrimSpace(root) == "" {
			return
		}
		// Support pointing directly at a single plugin folder (useful for DevPluginDirs).
		if _, err := os.Stat(filepath.Join(root, ManifestFilename)); err == nil {
			if mf, err := LoadManifest(root); err == nil {
				if _, exists := found[mf.ID]; !exists {
					found[mf.ID] = discovered{manifest: mf, dir: root, source: src}
				}
			}
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "cache" {
				continue
			}
			sub := filepath.Join(root, e.Name())
			mf, err := LoadManifest(sub)
			if err != nil {
				continue
			}
			if _, exists := found[mf.ID]; !exists {
				found[mf.ID] = discovered{manifest: mf, dir: sub, source: src}
			}
		}
	}

	m.mu.RLock()
	userDir := m.userDir
	devDirs := append([]string(nil), m.devDirs...)
	bundledDirs := append([]string(nil), m.bundledDirs...)
	m.mu.RUnlock()

	scanRoot(userDir, SourceInstalled)
	for _, d := range devDirs {
		scanRoot(d, SourceDev)
	}
	for _, d := range bundledDirs {
		scanRoot(d, SourceBundled)
	}

	granted := loadGrantedPermissionsMap(userDir)
	var toStop []*Instance

	m.mu.Lock()
	m.grantedPerms = granted
	for id, inst := range m.instances {
		d, stillThere := found[id]
		if !stillThere || inst.Dir != d.dir || inst.Manifest.Version != d.manifest.Version || len(inst.Manifest.Permissions) != len(d.manifest.Permissions) {
			toStop = append(toStop, inst)
			delete(m.instances, id)
		}
	}
	for id, d := range found {
		if _, exists := m.instances[id]; exists {
			continue
		}
		pluginID := id
		inst := NewInstance(d.manifest, d.dir, d.source, func() godeplugin.InitParams {
			return m.buildInitParams(pluginID)
		}, m.onNotify)
		inst.SetPersistStateHandler(m.handlePersistState)
		m.instances[id] = inst
	}
	m.order = m.order[:0]
	for id := range m.instances {
		m.order = append(m.order, id)
	}
	sort.Strings(m.order)
	m.catalogVersion.Add(1)
	m.toolIndex = make(map[string]string)
	m.toolDefs = nil
	m.mu.Unlock()

	for _, inst := range toStop {
		_ = inst.Stop()
	}
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *Manager) buildInitParams(pluginID string) godeplugin.InitParams {
	p := godeplugin.InitParams{
		ProtocolVersion: godeplugin.ProtocolVersion,
		GodeVersion:     "dev",
		Locale:          "zh-Hans",
	}
	if m.cfgProvider != nil {
		if v := m.cfgProvider.GodeVersion(); v != "" {
			p.GodeVersion = v
		}
		if loc := m.cfgProvider.Locale(); loc != "" {
			p.Locale = loc
		}
		p.WorkspaceRoots = m.cfgProvider.WorkspaceRoots()
		p.Config = m.cfgProvider.PluginConfig(pluginID)
		p.Secrets = m.resolvePluginSecrets(pluginID)
	}
	return p
}

func (m *Manager) resolvePluginSecrets(pluginID string) map[string]string {
	if m.cfgProvider == nil {
		return nil
	}
	refs := m.cfgProvider.PluginSecretRefs(pluginID)
	if len(refs) == 0 {
		return nil
	}
	out := make(map[string]string, len(refs))
	for k, ref := range refs {
		if v, err := secrets.Resolve(secrets.ServicePlugins, ref); err == nil && v != "" {
			out[k] = v
		}
	}
	return out
}

func (m *Manager) isEnabled(pluginID string) bool {
	if m.cfgProvider == nil {
		return true
	}
	return m.cfgProvider.PluginEnabled(pluginID)
}

// Instance returns the supervised Instance for pluginID, if discovered.
func (m *Manager) Instance(pluginID string) (*Instance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[pluginID]
	return inst, ok
}

// CatalogVersion changes when discovery replaces the set of plugin manifests.
// Consumers also invalidate their snapshot on changes to enablement settings.
func (m *Manager) CatalogVersion() uint64 { return m.catalogVersion.Load() }

// List returns deterministic snapshots of all discovered plugins.
func (m *Manager) List() []PluginSnapshot {
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	out := make([]PluginSnapshot, 0, len(insts))
	for _, inst := range insts {
		st, lastErr := inst.State()
		statusText, conn := inst.StatusInfo()
		out = append(out, PluginSnapshot{
			Manifest:   inst.Manifest,
			Dir:        inst.Dir,
			Source:     inst.Source,
			Enabled:    m.isEnabled(inst.Manifest.ID),
			State:      st,
			LastError:  lastErr,
			StatusText: statusText,
			Connected:  conn,
		})
	}
	return out
}

// SidebarContributions returns all sidebar tabs contributed by enabled plugins.
func (m *Manager) SidebarContributions() []SidebarContribution {
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	var out []SidebarContribution
	for _, inst := range insts {
		if !m.isEnabled(inst.Manifest.ID) {
			continue
		}
		for _, sv := range inst.Manifest.Contributes.SidebarViews {
			out = append(out, SidebarContribution{
				PluginID: inst.Manifest.ID,
				View:     sv,
			})
		}
	}
	return out
}

// CommandEntries returns all Command Palette commands contributed by enabled plugins.
func (m *Manager) CommandEntries() []CommandEntry {
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	var out []CommandEntry
	for _, inst := range insts {
		if !m.isEnabled(inst.Manifest.ID) {
			continue
		}
		for _, cmd := range inst.Manifest.Contributes.Commands {
			out = append(out, CommandEntry{
				PluginID: inst.Manifest.ID,
				Command:  cmd,
			})
		}
	}
	return out
}

// StatusBarEntries returns status bar pills for enabled plugins that declare them.
func (m *Manager) StatusBarEntries() []StatusBarEntry {
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	var out []StatusBarEntry
	for _, inst := range insts {
		if !m.isEnabled(inst.Manifest.ID) {
			continue
		}
		st, _ := inst.State()
		statusText, conn := inst.StatusInfo()
		for _, sb := range inst.Manifest.Contributes.StatusBar {
			lbl := sb.Label
			if lbl == "" {
				lbl = inst.Manifest.Name
			}
			out = append(out, StatusBarEntry{
				PluginID:   inst.Manifest.ID,
				ID:         sb.ID,
				Label:      lbl,
				StatusText: statusText,
				Connected:  conn,
				State:      st,
			})
		}
	}
	return out
}

// PushConfig notifies a running plugin that its settings/secrets changed.
func (m *Manager) PushConfig(ctx context.Context, pluginID string) error {
	inst, ok := m.Instance(pluginID)
	if !ok {
		return nil
	}
	var cfg map[string]string
	if m.cfgProvider != nil {
		cfg = m.cfgProvider.PluginConfig(pluginID)
	}
	return inst.PushConfig(ctx, cfg, m.resolvePluginSecrets(pluginID))
}

// StopPlugin stops one plugin subprocess cleanly (e.g. when disabled or before upgrade).
func (m *Manager) StopPlugin(pluginID string) error {
	inst, ok := m.Instance(pluginID)
	if !ok {
		return nil
	}
	return inst.Stop()
}

// DetachForSwap removes pluginID from Manager and stops its process so Installer
// can atomically swap files on disk without concurrent callers restarting the old binary.
func (m *Manager) DetachForSwap(pluginID string) error {
	m.mu.Lock()
	inst, ok := m.instances[pluginID]
	if ok {
		delete(m.instances, pluginID)
		kept := m.order[:0]
		for _, id := range m.order {
			if id != pluginID {
				kept = append(kept, id)
			}
		}
		m.order = kept
		m.catalogVersion.Add(1)
		m.toolIndex = make(map[string]string)
		m.toolDefs = nil
	}
	m.mu.Unlock()
	if ok && inst != nil {
		return inst.Stop()
	}
	return nil
}

// EffectivePermissions returns the enforced permission set for inst: for
// marketplace-installed plugins with an installed.json record, only explicitly
// granted permissions apply; for bundled/dev plugins, manifest permissions apply.
func (m *Manager) EffectivePermissions(inst *Instance) []string {
	if inst == nil {
		return nil
	}
	if inst.Source == SourceInstalled {
		m.mu.RLock()
		granted, hasRec := m.grantedPerms[inst.Manifest.ID]
		m.mu.RUnlock()
		if hasRec {
			return append([]string(nil), granted...)
		}
	}
	return inst.Manifest.Permissions
}

// Close shuts down every running plugin subprocess cleanly and prevents future spawns.
func (m *Manager) Close() {
	m.closed.Store(true)
	m.mu.Lock()
	insts := make([]*Instance, 0, len(m.instances))
	for _, inst := range m.instances {
		insts = append(insts, inst)
	}
	m.instances = make(map[string]*Instance)
	m.order = nil
	m.catalogVersion.Add(1)
	m.toolIndex = make(map[string]string)
	m.toolDefs = nil
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, inst := range insts {
		wg.Add(1)
		go func(p *Instance) {
			defer wg.Done()
			_ = p.Stop()
		}(inst)
	}
	wg.Wait()
}

// ResolvePluginURI extracts (pluginID, true) from "gode-plugin://<pluginID>/..." or "gode-asset://<pluginID>/...".
func ResolvePluginURI(rawURI string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil {
		return "", false
	}
	if u.Scheme != "gode-plugin" && u.Scheme != "gode-asset" {
		return "", false
	}
	host := strings.TrimSpace(u.Host)
	if host == "" {
		return "", false
	}
	return host, true
}

// OpenDocument routes a "gode-plugin://<pluginID>/..." URI to the owning plugin.
func (m *Manager) OpenDocument(ctx context.Context, uri string, refresh bool) (godeplugin.DocumentView, error) {
	pluginID, ok := ResolvePluginURI(uri)
	if !ok {
		return godeplugin.DocumentView{}, fmt.Errorf("invalid plugin document URI: %q", uri)
	}
	if !m.isEnabled(pluginID) {
		return godeplugin.DocumentView{}, fmt.Errorf("plugin %s is disabled", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return godeplugin.DocumentView{}, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	return inst.OpenDocument(ctx, godeplugin.DocumentOpenParams{URI: uri, Refresh: refresh})
}

// ResolveAsset fetches authenticated media bytes for a plugin asset URL, using
// AssetCache first and delegating cache misses to the plugin's asset/resolve RPC.
func (m *Manager) ResolveAsset(ctx context.Context, pluginID, rawURL string) ([]byte, error) {
	if pluginID == "" {
		if id, ok := ResolvePluginURI(rawURL); ok {
			pluginID = id
		}
	}
	if pluginID == "" {
		return nil, errors.New("plugin ID is required to resolve asset")
	}
	if cached, ok := m.assets.Get(pluginID, rawURL); ok {
		return cached, nil
	}
	if !m.isEnabled(pluginID) {
		return nil, fmt.Errorf("plugin %s is disabled", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return nil, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	res, err := inst.ResolveAsset(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(res.DataBase64)
	if err != nil {
		return nil, fmt.Errorf("decode asset base64: %w", err)
	}
	if len(raw) > MaxAssetBytes {
		return nil, fmt.Errorf("asset exceeds %d bytes", MaxAssetBytes)
	}
	_ = m.assets.Put(pluginID, rawURL, raw)
	return raw, nil
}

// ExecuteAction routes an action/execute call to pluginID.
func (m *Manager) ExecuteAction(ctx context.Context, pluginID string, params godeplugin.ActionExecuteParams) (godeplugin.ActionExecuteResult, error) {
	if !m.isEnabled(pluginID) {
		return godeplugin.ActionExecuteResult{}, fmt.Errorf("plugin %s is disabled", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return godeplugin.ActionExecuteResult{}, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	return inst.ExecuteAction(ctx, params)
}

// QueryView routes a view/query call to pluginID.
func (m *Manager) QueryView(ctx context.Context, pluginID string, params godeplugin.ViewQueryParams) (godeplugin.ViewQueryResult, error) {
	if !m.isEnabled(pluginID) {
		return godeplugin.ViewQueryResult{}, fmt.Errorf("plugin %s is disabled", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return godeplugin.ViewQueryResult{}, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	return inst.QueryView(ctx, params)
}

// TestConnection tests connectivity for pluginID.
func (m *Manager) TestConnection(ctx context.Context, pluginID string) (godeplugin.TestConnectionResult, error) {
	if m.closed.Load() {
		return godeplugin.TestConnectionResult{}, errors.New("plugin manager is closed")
	}
	if !m.isEnabled(pluginID) {
		return godeplugin.TestConnectionResult{}, fmt.Errorf("插件 %s 当前已禁用，请先启用后再测试连接", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return godeplugin.TestConnectionResult{}, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	return inst.TestConnection(ctx)
}

// MatchExternalURL checks whether any enabled plugin claims to handle an external
// HTTP(S) URL (via contributes.urlHosts or configured siteURL) so Gode's Markdown
// viewer can intercept and open it inside a native plugin tab instead of a browser.
func (m *Manager) MatchExternalURL(rawURL string) (pluginID string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	for _, inst := range insts {
		if !m.isEnabled(inst.Manifest.ID) {
			continue
		}
		for _, pattern := range inst.Manifest.Contributes.URLHosts {
			if matchHostPattern(host, pattern) {
				return inst.Manifest.ID, true
			}
		}
		if m.cfgProvider != nil {
			cfg := m.cfgProvider.PluginConfig(inst.Manifest.ID)
			for _, key := range []string{"siteURL", "jiraBaseURL", "confluenceBaseURL"} {
				if cu, err := url.Parse(strings.TrimSpace(cfg[key])); err == nil && strings.EqualFold(cu.Hostname(), host) {
					return inst.Manifest.ID, true
				}
			}
		}
	}
	return "", false
}

func matchHostPattern(host, pattern string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if pattern == "" {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".atlassian.net"
		return strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	}
	return host == pattern
}

func (m *Manager) handlePersistState(pluginID string, st godeplugin.HostPersistStateParams) {
	if m.closed.Load() || m.onPersistState == nil {
		return
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return
	}
	// Check whether plugin is permitted to write OS Keychain secrets.
	allowSecrets := false
	for _, perm := range m.EffectivePermissions(inst) {
		if perm == "secrets:read-write" {
			allowSecrets = true
			break
		}
	}
	sanitized := godeplugin.HostPersistStateParams{
		RefreshLocal: st.RefreshLocal,
		RefreshTabs:  st.RefreshTabs,
		StatusText:   st.StatusText,
		Connected:    st.Connected,
		RefreshViews: st.RefreshViews,
	}
	if len(st.Config) > 0 {
		cfg := make(map[string]string, len(st.Config))
		for k, v := range st.Config {
			if !isSafeStateKey(k) || looksLikeSecretKey(k) {
				continue
			}
			cfg[k] = v
		}
		if len(cfg) > 0 {
			sanitized.Config = cfg
		}
	}
	if allowSecrets {
		if len(st.Secrets) > 0 {
			secs := make(map[string]string, len(st.Secrets))
			for k, v := range st.Secrets {
				if !isSafeStateKey(k) {
					continue
				}
				secs[k] = v
			}
			if len(secs) > 0 {
				sanitized.Secrets = secs
			}
		}
		for _, k := range st.DeleteSecrets {
			if isSafeStateKey(k) {
				sanitized.DeleteSecrets = append(sanitized.DeleteSecrets, k)
			}
		}
	}
	m.onPersistState(pluginID, sanitized)
}

func isSafeStateKey(k string) bool {
	if len(k) == 0 || len(k) > 64 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func looksLikeSecretKey(k string) bool {
	low := strings.ToLower(k)
	return strings.Contains(low, "secret") || strings.Contains(low, "token") || strings.Contains(low, "password")
}
