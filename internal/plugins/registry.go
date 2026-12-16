package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"gode/internal/config"
	"gode/internal/secrets"
	"gode/pkg/godeplugin"
)

const (
	// RegistrySchemaVersion is the supported plugin marketplace index schema version.
	RegistrySchemaVersion = 1
	maxRegistryIndexBytes = 16 << 20
	maxReadmeBytes        = 2 << 20
)

// RegistryIndex is the top-level JSON schema served by official and private plugin registries.
type RegistryIndex struct {
	SchemaVersion int              `json:"schemaVersion"`
	GeneratedAt   string           `json:"generatedAt,omitempty"`
	Plugins       []RegistryPlugin `json:"plugins"`
}

// RegistryPlugin describes one plugin listing in a marketplace registry.
type RegistryPlugin struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Publisher string            `json:"publisher,omitempty"`
	Category  string            `json:"category,omitempty"`
	Tags      []string          `json:"tags,omitempty"`
	Summary   string            `json:"summary,omitempty"`
	ReadmeURL string            `json:"readmeUrl,omitempty"`
	Homepage  string            `json:"homepage,omitempty"`
	Latest    string            `json:"latest"`
	Versions  []RegistryVersion `json:"versions"`
}

// RegistryVersion describes one downloadable release of a plugin.
type RegistryVersion struct {
	CapabilityProfile *godeplugin.CapabilityProfile `json:"capabilityProfile,omitempty"`
	Version           string                        `json:"version"`
	MinGodeVersion    string                        `json:"minGodeVersion,omitempty"`
	ProtocolVersion   int                           `json:"protocolVersion,omitempty"`
	Changelog         string                        `json:"changelog,omitempty"`
	Permissions       []string                      `json:"permissions,omitempty"`
	Artifacts         map[string]RegistryArtifact   `json:"artifacts"`
}

// RegistryArtifact points to one platform-specific compressed plugin archive + SHA-256 digest.
type RegistryArtifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// MarketplaceEntry merges a remote RegistryPlugin with local installation state for UI display.
type MarketplaceEntry struct {
	RegistryID       string
	RegistryName     string
	RegistryURL      string
	RegistryTokenRef string
	Plugin           RegistryPlugin
	LatestVersion    *RegistryVersion
	Installed        bool
	InstalledVersion string
	UpdateAvailable  bool
	NewPermissions   []string // permissions requested by latest version not yet granted
}

// RegistryFetchError records a non-fatal error fetching one registry source.
type RegistryFetchError struct {
	RegistryID string
	Name       string
	Err        error
}

// RegistryClient fetches and caches plugin indexes from official and private registries.
type RegistryClient struct {
	CacheDir string
	HTTP     *http.Client
}

// NewRegistryClient creates a RegistryClient storing ETag caches under cacheDir.
func NewRegistryClient(cacheDir string) *RegistryClient {
	if cacheDir == "" {
		cacheDir = filepath.Join(DefaultUserPluginsDir(), "cache")
	}
	return &RegistryClient{
		CacheDir: cacheDir,
		HTTP: &http.Client{
			Timeout:       20 * time.Second,
			CheckRedirect: stripAuthOnCrossOriginRedirect,
		},
	}
}

func stripAuthOnCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && !sameOriginURL(via[0].URL, req.URL) {
		req.Header.Del("Authorization")
	}
	return nil
}

func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func shouldSendBearerToken(registryURL, targetURL string) bool {
	ru, err1 := url.Parse(strings.TrimSpace(registryURL))
	tu, err2 := url.Parse(strings.TrimSpace(targetURL))
	if err1 != nil || err2 != nil || !sameOriginURL(ru, tu) {
		return false
	}
	if strings.EqualFold(tu.Scheme, "https") {
		return true
	}
	// Allow plain HTTP only for localhost / 127.0.0.1 (local dev & unit tests).
	host := strings.ToLower(tu.Hostname())
	return strings.EqualFold(tu.Scheme, "http") && (host == "127.0.0.1" || host == "localhost" || host == "::1")
}

func isLocalSourceURL(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.HasPrefix(strings.ToLower(s), "file://") || filepath.IsAbs(s)
}

// fileURLToPath converts a file:// URL or filesystem path to a native OS path
// (including stripping leading "/" before Windows drive letters like "/C:/...").
func fileURLToPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return s, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", err
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return `\\` + u.Host + filepath.FromSlash(p), nil
		}
		if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'a' && p[1] <= 'z') || (p[1] >= 'A' && p[1] <= 'Z')) && p[2] == ':' {
			p = p[1:]
		}
	}
	return filepath.FromSlash(p), nil
}

// LatestVersionEntry returns the RegistryVersion matching p.Latest (or the first version).
func (p RegistryPlugin) LatestVersionEntry() *RegistryVersion {
	for i := range p.Versions {
		if p.Versions[i].Version == p.Latest {
			v := p.Versions[i]
			return &v
		}
	}
	if len(p.Versions) > 0 {
		v := p.Versions[0]
		return &v
	}
	return nil
}

// ArtifactForPlatform picks the artifact matching (goos, goarch) or falls back to "any".
func (v RegistryVersion) ArtifactForPlatform(goos, goarch string) (RegistryArtifact, bool) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if a, ok := v.Artifacts[PlatformKey(goos, goarch)]; ok && strings.TrimSpace(a.URL) != "" {
		return a, true
	}
	if a, ok := v.Artifacts["any"]; ok && strings.TrimSpace(a.URL) != "" {
		return a, true
	}
	return RegistryArtifact{}, false
}

func isExtensionPermission(perm string) bool {
	switch strings.TrimSpace(perm) {
	case godeplugin.PermissionDocumentRead, godeplugin.PermissionDocumentWrite, godeplugin.PermissionWebView, godeplugin.PermissionStorage:
		return true
	}
	return false
}

// PermissionDiff returns permissions present in requested that are not yet in granted.
func PermissionDiff(granted, requested []string) []string {
	have := make(map[string]bool, len(granted))
	for _, g := range granted {
		have[strings.TrimSpace(g)] = true
	}
	var added []string
	for _, req := range requested {
		r := strings.TrimSpace(req)
		if r != "" && !have[r] {
			added = append(added, r)
		}
	}
	return added
}

// FetchRegistry downloads (or uses ETag-validated cache for) a single registry index.
func (c *RegistryClient) FetchRegistry(ctx context.Context, reg config.PluginRegistryConfig) (RegistryIndex, error) {
	rawURL := strings.TrimSpace(reg.URL)
	if rawURL == "" {
		return RegistryIndex{}, errors.New("registry URL is empty")
	}
	if isLocalSourceURL(rawURL) {
		path, err := fileURLToPath(rawURL)
		if err != nil {
			return RegistryIndex{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return RegistryIndex{}, fmt.Errorf("read local registry %s: %w", path, err)
		}
		return parseRegistryIndex(data)
	}

	cachePath := filepath.Join(c.CacheDir, "registry-"+sanitizeCacheSegment(reg.ID)+".json")
	etagPath := cachePath + ".etag"
	cachedETag, _ := os.ReadFile(etagPath)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return RegistryIndex{}, err
	}
	req.Header.Set("Accept", "application/json")
	if etag := strings.TrimSpace(string(cachedETag)); etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if strings.TrimSpace(reg.TokenRef) != "" {
		tok, err := secrets.Resolve(secrets.ServicePlugins, reg.TokenRef)
		if err != nil {
			return RegistryIndex{}, fmt.Errorf("resolve registry token: %w", err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		// Graceful offline fallback to cached registry index.
		if cached, rerr := os.ReadFile(cachePath); rerr == nil && len(cached) > 0 {
			return parseRegistryIndex(cached)
		}
		return RegistryIndex{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		cached, rerr := os.ReadFile(cachePath)
		if rerr == nil && len(cached) > 0 {
			return parseRegistryIndex(cached)
		}
		return RegistryIndex{}, errors.New("registry returned 304 Not Modified but cache is missing")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if cached, rerr := os.ReadFile(cachePath); rerr == nil && len(cached) > 0 {
			return parseRegistryIndex(cached)
		}
		return RegistryIndex{}, fmt.Errorf("registry HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryIndexBytes+1))
	if err != nil {
		return RegistryIndex{}, err
	}
	if len(body) > maxRegistryIndexBytes {
		return RegistryIndex{}, errors.New("registry index exceeds 16 MiB limit")
	}
	idx, err := parseRegistryIndex(body)
	if err != nil {
		return RegistryIndex{}, err
	}
	if c.CacheDir != "" {
		_ = os.MkdirAll(c.CacheDir, 0o755)
		_ = atomicWriteFile(cachePath, body, 0o644)
		if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
			_ = atomicWriteFile(etagPath, []byte(etag), 0o644)
		}
	}
	return idx, nil
}

func parseRegistryIndex(data []byte) (RegistryIndex, error) {
	var idx RegistryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return RegistryIndex{}, fmt.Errorf("parse registry index: %w", err)
	}
	if idx.SchemaVersion != 0 && idx.SchemaVersion != RegistrySchemaVersion {
		return RegistryIndex{}, fmt.Errorf("unsupported registry schemaVersion %d", idx.SchemaVersion)
	}
	return idx, nil
}

// FetchAll aggregates all enabled registries in priority order (first registry wins on duplicate ID)
// and enriches entries with local installation status and upgrade diffs.
func (c *RegistryClient) FetchAll(ctx context.Context, registries []config.PluginRegistryConfig, installed InstalledManifest, localSnapshots []PluginSnapshot) ([]MarketplaceEntry, []RegistryFetchError) {
	installedMap := map[string]InstalledRecord{}
	for _, r := range installed.Plugins {
		installedMap[r.ID] = r
	}
	localVerMap := map[string]string{}
	for _, s := range localSnapshots {
		localVerMap[s.Manifest.ID] = s.Manifest.Version
	}

	seen := map[string]bool{}
	var entries []MarketplaceEntry
	var errs []RegistryFetchError

	for _, reg := range registries {
		if !reg.Enabled || strings.TrimSpace(reg.URL) == "" {
			continue
		}
		idx, err := c.FetchRegistry(ctx, reg)
		if err != nil {
			errs = append(errs, RegistryFetchError{RegistryID: reg.ID, Name: reg.Name, Err: err})
			continue
		}
		for _, p := range idx.Plugins {
			if p.ID == "" || seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			latest := p.LatestVersionEntry()
			entry := MarketplaceEntry{
				RegistryID:       reg.ID,
				RegistryName:     reg.Name,
				RegistryURL:      reg.URL,
				RegistryTokenRef: reg.TokenRef,
				Plugin:           p,
				LatestVersion:    latest,
			}
			if rec, ok := installedMap[p.ID]; ok {
				entry.Installed = true
				entry.InstalledVersion = rec.Version
				if latest != nil {
					if CompareSemver(latest.Version, rec.Version) > 0 {
						entry.UpdateAvailable = true
					}
					granted := rec.GrantedPermissions
					if !rec.ExtensionsApproved {
						// Legacy direct installs copied declarations without confirming them.
						granted = slices.DeleteFunc(slices.Clone(granted), isExtensionPermission)
					}
					entry.NewPermissions = PermissionDiff(granted, latest.Permissions)
				}
			} else if ver, ok := localVerMap[p.ID]; ok {
				entry.Installed = true
				entry.InstalledVersion = ver
				if latest != nil {
					if CompareSemver(latest.Version, ver) > 0 {
						entry.UpdateAvailable = true
					}
					entry.NewPermissions = latest.Permissions
				}
			} else if latest != nil {
				entry.NewPermissions = latest.Permissions
			}
			entries = append(entries, entry)
		}
	}

	// Include locally discovered bundled/dev/installed plugins that aren't yet in any remote registry
	// so users always see official bundled plugins in Discover even offline.
	for _, s := range localSnapshots {
		id := s.Manifest.ID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		regID := string(s.Source)
		regName := "Local Plugin"
		switch s.Source {
		case SourceBundled:
			regName = "Gode Built-in"
		case SourceDev:
			regName = "Local Dev"
		case SourceInstalled:
			regName = "Installed"
		}
		ver := &RegistryVersion{
			Version:         s.Manifest.Version,
			MinGodeVersion:  s.Manifest.Engines.Gode,
			ProtocolVersion: s.Manifest.Engines.Protocol,
			Permissions:     append([]string(nil), s.Manifest.Permissions...),
		}
		entries = append(entries, MarketplaceEntry{
			RegistryID:       regID,
			RegistryName:     regName,
			Installed:        true,
			InstalledVersion: s.Manifest.Version,
			LatestVersion:    ver,
			Plugin: RegistryPlugin{
				ID:        id,
				Name:      s.Manifest.Name,
				Publisher: s.Manifest.Publisher,
				Category:  s.Manifest.Category,
				Tags:      append([]string(nil), s.Manifest.Tags...),
				Summary:   s.Manifest.Description,
				Homepage:  s.Manifest.Homepage,
				Latest:    s.Manifest.Version,
				Versions:  []RegistryVersion{*ver},
			},
		})
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].UpdateAvailable != entries[j].UpdateAvailable {
			return entries[i].UpdateAvailable
		}
		return strings.ToLower(entries[i].Plugin.Name) < strings.ToLower(entries[j].Plugin.Name)
	})
	return entries, errs
}

// FetchReadme downloads a plugin's Markdown README for display in the Marketplace detail pane.
// Local file:// README URLs are permitted only when registryURL itself is local;
// Bearer tokens are sent only to same-origin endpoints.
func (c *RegistryClient) FetchReadme(ctx context.Context, registryURL, readmeURL, tokenRef string) (string, error) {
	readmeURL = strings.TrimSpace(readmeURL)
	if readmeURL == "" {
		return "", nil
	}
	if isLocalSourceURL(readmeURL) {
		if !isLocalSourceURL(registryURL) {
			return "", errors.New("refusing local file README from remote registry")
		}
		p, err := fileURLToPath(readmeURL)
		if err != nil {
			return "", err
		}
		b, err := os.ReadFile(p)
		return string(b), err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readmeURL, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tokenRef) != "" && shouldSendBearerToken(registryURL, readmeURL) {
		if tok, err := secrets.Resolve(secrets.ServicePlugins, tokenRef); err == nil && tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("readme HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReadmeBytes))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
