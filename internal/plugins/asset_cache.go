package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	// MaxAssetBytes caps a single cached plugin media asset (10 MiB).
	MaxAssetBytes = 10 << 20
	// maxCachedAssetsPerPlugin bounds disk growth per plugin directory.
	maxCachedAssetsPerPlugin = 200
)

// AssetCache stores authenticated plugin images/media on disk keyed by URL hash.
type AssetCache struct {
	mu      sync.Mutex
	baseDir string
}

// NewAssetCache creates an AssetCache rooted at baseDir (e.g. ~/.config/gode/cache/plugins).
func NewAssetCache(baseDir string) *AssetCache {
	return &AssetCache{baseDir: baseDir}
}

func (c *AssetCache) assetPath(pluginID, rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	name := hex.EncodeToString(sum[:])
	safeID := sanitizeCacheSegment(pluginID)
	return filepath.Join(c.baseDir, safeID, name)
}

// Get returns cached bytes if present on disk.
func (c *AssetCache) Get(pluginID, rawURL string) ([]byte, bool) {
	if c == nil || c.baseDir == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.assetPath(pluginID, rawURL)
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// Put writes asset bytes atomically to disk and prunes oldest entries if over budget.
func (c *AssetCache) Put(pluginID, rawURL string, data []byte) error {
	if c == nil || c.baseDir == "" {
		return nil
	}
	if len(data) == 0 {
		return nil
	}
	if len(data) > MaxAssetBytes {
		return fmt.Errorf("asset exceeds max size (%d > %d)", len(data), MaxAssetBytes)
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	p := c.assetPath(pluginID, rawURL)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".asset-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	c.pruneLocked(dir)
	return nil
}

func (c *AssetCache) pruneLocked(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxCachedAssetsPerPlugin {
		return
	}
	type fileAge struct {
		path    string
		modTime int64
	}
	files := make([]fileAge, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fileAge{
			path:    filepath.Join(dir, e.Name()),
			modTime: info.ModTime().UnixNano(),
		})
	}
	if len(files) <= maxCachedAssetsPerPlugin {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime < files[j].modTime })
	removeCount := len(files) - maxCachedAssetsPerPlugin
	for i := 0; i < removeCount; i++ {
		_ = os.Remove(files[i].path)
	}
}

func sanitizeCacheSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if out == "" || out == "." || out == ".." {
		return "plugin"
	}
	return out
}
