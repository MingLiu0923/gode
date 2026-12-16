// Package plugins implements Gode's out-of-process plugin host, declarative UI
// protocol bridge, MCP tool aggregation, registry discovery, and SHA-256 verified
// plugin marketplace installer.
package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"gode/pkg/godeplugin"
)

// ManifestFilename is the canonical plugin metadata file at the root of every plugin directory.
const ManifestFilename = "gode-plugin.json"

var pluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// LoadManifest reads and validates gode-plugin.json from dir.
func LoadManifest(dir string) (godeplugin.Manifest, error) {
	path := filepath.Join(dir, ManifestFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		return godeplugin.Manifest{}, fmt.Errorf("read %s: %w", path, err)
	}
	var m godeplugin.Manifest
	if err := decodeManifest(data, &m); err != nil {
		return godeplugin.Manifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := ValidateManifest(m); err != nil {
		return godeplugin.Manifest{}, fmt.Errorf("invalid manifest %s: %w", path, err)
	}
	return m, nil
}

// ValidateManifest checks required manifest fields and protocol constraints.
func ValidateManifest(m godeplugin.Manifest) error {
	if !pluginIDRe.MatchString(strings.TrimSpace(m.ID)) {
		return fmt.Errorf("invalid plugin id %q (must match %s)", m.ID, pluginIDRe.String())
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("name is required")
	}
	if strings.TrimSpace(m.Version) == "" {
		return errors.New("version is required")
	}
	if m.Engines.Protocol != 0 && m.Engines.Protocol != godeplugin.ProtocolVersion {
		return fmt.Errorf("engines.protocol: unsupported protocol version %d (host supports %d)", m.Engines.Protocol, godeplugin.ProtocolVersion)
	}
	switch strings.TrimSpace(m.Runtime.Kind) {
	case "stdio-rpc":
		if len(m.Runtime.Entry) == 0 {
			return errors.New("stdio-rpc plugin must declare runtime.entry")
		}
	case "declarative":
		// Zero-process bundle.
	default:
		return fmt.Errorf("unsupported runtime.kind %q", m.Runtime.Kind)
	}
	if m.Contributes.HasExtensions() {
		return validateExtensions(m)
	}
	return nil
}

// PlatformKey returns "<goos>-<goarch>" (e.g. "darwin-arm64").
func PlatformKey(goos, goarch string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return goos + "-" + goarch
}

// ResolveEntry resolves the executable path for (goos, goarch) inside pluginDir,
// preventing path traversal outside pluginDir.
func ResolveEntry(m godeplugin.Manifest, pluginDir, goos, goarch string) (string, error) {
	if m.Runtime.Kind != "stdio-rpc" {
		return "", nil
	}
	key := PlatformKey(goos, goarch)
	rel := strings.TrimSpace(m.Runtime.Entry[key])
	if rel == "" {
		rel = strings.TrimSpace(m.Runtime.Entry["any"])
	}
	if rel == "" {
		return "", fmt.Errorf("plugin %s has no entry for platform %s", m.ID, key)
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("plugin %s entry must be relative, got %q", m.ID, rel)
	}
	absDir, err := filepath.Abs(pluginDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Clean(filepath.Join(absDir, rel))
	if m.Contributes.HasExtensions() {
		if err := checkExtensionFile(absDir, "", rel); err != nil {
			return "", fmt.Errorf("plugin %s runtime.entry %q: %w", m.ID, rel, err)
		}
		return joined, nil
	}
	if joined != absDir && !strings.HasPrefix(joined, absDir+string(filepath.Separator)) {
		return "", fmt.Errorf("plugin %s entry escapes plugin dir: %q", m.ID, rel)
	}
	info, err := os.Stat(joined)
	if err != nil {
		return "", fmt.Errorf("plugin %s entry %q: %w", m.ID, joined, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("plugin %s entry %q is a directory", m.ID, joined)
	}
	// Verify symlink resolution stays strictly inside pluginDir.
	realDir, err1 := filepath.EvalSymlinks(absDir)
	realEntry, err2 := filepath.EvalSymlinks(joined)
	if err1 == nil && err2 == nil {
		realDir = filepath.Clean(realDir)
		realEntry = filepath.Clean(realEntry)
		if realEntry != realDir && !strings.HasPrefix(realEntry, realDir+string(filepath.Separator)) {
			return "", fmt.Errorf("plugin %s entry symlink escapes plugin dir: %q", m.ID, rel)
		}
	}
	return joined, nil
}

// CompareSemver compares two semantic version strings (with optional leading "v").
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		n, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
		out[i] = n
	}
	return out
}

// VersionSatisfies checks whether current satisfies minConstraint (e.g. ">=0.6.13" or "0.6.13").
// Empty constraint or non-semver dev version ("dev") always satisfies.
func VersionSatisfies(current, minConstraint string) bool {
	minConstraint = strings.TrimSpace(minConstraint)
	if minConstraint == "" {
		return true
	}
	current = strings.TrimSpace(current)
	if current == "" || strings.EqualFold(current, "dev") {
		return true
	}
	minVer := strings.TrimSpace(strings.TrimPrefix(minConstraint, ">="))
	return CompareSemver(current, minVer) >= 0
}
