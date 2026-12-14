package plugins

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gode/internal/secrets"
	"gode/pkg/godeplugin"
)

const (
	installedFilename      = "installed.json"
	maxArchiveBytes        = 100 << 20 // 100 MiB archive cap
	maxExtractedFileBytes  = 100 << 20
	maxTotalExtractedBytes = 256 << 20 // 256 MiB aggregate cap (prevents decompression bombs)
	maxExtractedEntries    = 2000
)

// InstalledRecord persists metadata and granted permissions for one installed plugin.
type InstalledRecord struct {
	ID                 string   `json:"id"`
	Version            string   `json:"version"`
	RegistryID         string   `json:"registryId,omitempty"`
	SHA256             string   `json:"sha256,omitempty"`
	GrantedPermissions []string `json:"grantedPermissions,omitempty"`
	InstalledAt        string   `json:"installedAt"`
}

// InstalledManifest is stored at ~/.config/gode/plugins/installed.json.
type InstalledManifest struct {
	Plugins []InstalledRecord `json:"plugins"`
}

// InstallProgress reports live download/verification/extraction status to UI.
type InstallProgress struct {
	PluginID string
	Phase    string // "downloading", "verifying", "extracting", "activating", "done"
	Bytes    int64
	Total    int64
	Message  string
}

// Installer safely downloads, SHA-256 verifies, extracts, atomically swaps,
// and rolls back plugins inside UserPluginsDir.
type Installer struct {
	mu      sync.Mutex
	baseDir string
	mgr     *Manager
	HTTP    *http.Client

	// verifyHook is an optional post-extract verification callback (used by tests to verify rollback).
	verifyHook func(stagedDir string, mf godeplugin.Manifest) error
}

// NewInstaller creates an Installer targeting baseDir (default ~/.config/gode/plugins).
func NewInstaller(baseDir string, mgr *Manager) *Installer {
	if baseDir == "" {
		baseDir = DefaultUserPluginsDir()
	}
	return &Installer{
		baseDir: baseDir,
		mgr:     mgr,
		HTTP: &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 20 * time.Second,
			},
			Timeout:       5 * time.Minute,
			CheckRedirect: stripAuthOnCrossOriginRedirect,
		},
	}
}

func loadGrantedPermissionsMap(baseDir string) map[string][]string {
	out := make(map[string][]string)
	if baseDir == "" {
		return out
	}
	data, err := os.ReadFile(filepath.Join(baseDir, installedFilename))
	if err != nil {
		return out
	}
	var m InstalledManifest
	if json.Unmarshal(data, &m) != nil {
		return out
	}
	for _, r := range m.Plugins {
		out[r.ID] = append([]string(nil), r.GrantedPermissions...)
	}
	return out
}

// LoadInstalled reads ~/.config/gode/plugins/installed.json (returning empty manifest if absent).
func (ins *Installer) LoadInstalled() InstalledManifest {
	if ins == nil || ins.baseDir == "" {
		return InstalledManifest{}
	}
	data, err := os.ReadFile(filepath.Join(ins.baseDir, installedFilename))
	if err != nil {
		return InstalledManifest{}
	}
	var m InstalledManifest
	_ = json.Unmarshal(data, &m)
	return m
}

func (ins *Installer) saveInstalled(m InstalledManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(ins.baseDir, installedFilename), b, 0o644)
}

// InstallFromRegistry downloads, SHA-256 verifies, safely extracts, and hot-activates
// a plugin version from a MarketplaceEntry.
func (ins *Installer) InstallFromRegistry(
	ctx context.Context,
	entry MarketplaceEntry,
	ver RegistryVersion,
	grantedPerms []string,
	currentGodeVersion string,
	onProgress func(InstallProgress),
) (InstalledRecord, error) {
	if ver.ProtocolVersion != 0 && ver.ProtocolVersion != godeplugin.ProtocolVersion {
		return InstalledRecord{}, fmt.Errorf("插件协议版本 v%d 不兼容当前 Gode（仅支持 v%d）", ver.ProtocolVersion, godeplugin.ProtocolVersion)
	}
	if !VersionSatisfies(currentGodeVersion, ver.MinGodeVersion) {
		return InstalledRecord{}, fmt.Errorf("插件 %s %s 需要 Gode %s 或更高版本（当前 %s）", entry.Plugin.ID, ver.Version, ver.MinGodeVersion, currentGodeVersion)
	}
	art, ok := ver.ArtifactForPlatform(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return InstalledRecord{}, fmt.Errorf("插件 %s %s 没有适配当前平台 (%s) 的安装包", entry.Plugin.ID, ver.Version, PlatformKey(runtime.GOOS, runtime.GOARCH))
	}
	if strings.TrimSpace(art.SHA256) == "" {
		return InstalledRecord{}, fmt.Errorf("插件 %s %s 缺少 SHA-256 校验摘要，已拒绝安装", entry.Plugin.ID, ver.Version)
	}
	return ins.installArchive(ctx, installRequest{
		ExpectedID:      entry.Plugin.ID,
		ExpectedVersion: ver.Version,
		RegistryID:      entry.RegistryID,
		RegistryURL:     entry.RegistryURL,
		EnforceGranted:  true,
		ArchiveURL:      art.URL,
		ExpectedSHA256:  art.SHA256,
		TokenRef:        entry.RegistryTokenRef,
		GrantedPerms:    grantedPerms,
		OnProgress:      onProgress,
	})
}

// InstallFromURL installs a plugin directly from an archive URL (with optional expectedSHA256).
func (ins *Installer) InstallFromURL(
	ctx context.Context,
	archiveURL, expectedSHA256, tokenRef string,
	grantedPerms []string,
	onProgress func(InstallProgress),
) (InstalledRecord, error) {
	return ins.installArchive(ctx, installRequest{
		RegistryID:     "direct-url",
		RegistryURL:    archiveURL,
		ArchiveURL:     archiveURL,
		ExpectedSHA256: expectedSHA256,
		TokenRef:       tokenRef,
		GrantedPerms:   grantedPerms,
		OnProgress:     onProgress,
	})
}

type installRequest struct {
	ExpectedID      string
	ExpectedVersion string
	RegistryID      string
	RegistryURL     string
	EnforceGranted  bool
	ArchiveURL      string
	ExpectedSHA256  string
	TokenRef        string
	GrantedPerms    []string
	OnProgress      func(InstallProgress)
}

func (ins *Installer) installArchive(ctx context.Context, req installRequest) (InstalledRecord, error) {
	ins.mu.Lock()
	defer ins.mu.Unlock()

	if ins.baseDir == "" {
		return InstalledRecord{}, errors.New("plugin install directory is not configured")
	}
	if err := os.MkdirAll(ins.baseDir, 0o755); err != nil {
		return InstalledRecord{}, err
	}

	emit := func(phase, msg string, bytes, total int64) {
		if req.OnProgress != nil {
			req.OnProgress(InstallProgress{
				PluginID: req.ExpectedID,
				Phase:    phase,
				Bytes:    bytes,
				Total:    total,
				Message:  msg,
			})
		}
	}

	stagingRoot := filepath.Join(ins.baseDir, ".staging", randomHex(8))
	if err := os.MkdirAll(stagingRoot, 0o755); err != nil {
		return InstalledRecord{}, err
	}
	defer os.RemoveAll(stagingRoot)

	archivePath := filepath.Join(stagingRoot, "archive"+detectArchiveExt(req.ArchiveURL))
	emit("downloading", "正在下载插件安装包...", 0, 0)
	actualSHA, err := ins.downloadAndHash(ctx, req.RegistryURL, req.ArchiveURL, req.TokenRef, archivePath, func(written, total int64) {
		emit("downloading", "正在下载插件安装包...", written, total)
	})
	if err != nil {
		return InstalledRecord{}, fmt.Errorf("下载插件失败: %w", err)
	}

	emit("verifying", "正在校验 SHA-256 摘要...", 0, 0)
	wantSHA := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if wantSHA != "" && actualSHA != wantSHA {
		return InstalledRecord{}, fmt.Errorf("SHA-256 校验失败：期望 %s，实际 %s（文件可能被篡改或下载损坏）", wantSHA, actualSHA)
	}

	extractDir := filepath.Join(stagingRoot, "extracted")
	emit("extracting", "正在安全解压插件...", 0, 0)
	if err := extractArchiveSafe(archivePath, extractDir); err != nil {
		return InstalledRecord{}, fmt.Errorf("解压插件失败: %w", err)
	}

	pluginRoot, err := locateManifestRoot(extractDir)
	if err != nil {
		return InstalledRecord{}, err
	}
	mf, err := LoadManifest(pluginRoot)
	if err != nil {
		return InstalledRecord{}, err
	}
	if req.ExpectedID != "" && mf.ID != req.ExpectedID {
		return InstalledRecord{}, fmt.Errorf("插件清单 ID (%s) 与市场声明 (%s) 不一致", mf.ID, req.ExpectedID)
	}
	if req.ExpectedVersion != "" && mf.Version != req.ExpectedVersion {
		return InstalledRecord{}, fmt.Errorf("插件清单版本 (%s) 与市场声明 (%s) 不一致", mf.Version, req.ExpectedVersion)
	}
	if req.EnforceGranted {
		if extra := PermissionDiff(req.GrantedPerms, mf.Permissions); len(extra) > 0 {
			return InstalledRecord{}, fmt.Errorf("插件包声明了未经授权的额外权限 (%s)，已拒绝安装", strings.Join(extra, ", "))
		}
	}
	if mf.Runtime.Kind == "stdio-rpc" {
		entryPath, err := ResolveEntry(mf, pluginRoot, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return InstalledRecord{}, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(entryPath, 0o755)
		}
	}

	if ins.verifyHook != nil {
		if err := ins.verifyHook(pluginRoot, mf); err != nil {
			return InstalledRecord{}, err
		}
	}

	// Detach and stop existing instance before replacing binaries so no concurrent caller restarts it mid-swap.
	emit("activating", "正在安装并热激活插件...", 0, 0)
	if ins.mgr != nil {
		_ = ins.mgr.DetachForSwap(mf.ID)
	}

	targetDir := filepath.Join(ins.baseDir, mf.ID)
	backupDir := filepath.Join(ins.baseDir, ".backup-"+mf.ID+"-"+randomHex(4))
	hadBackup := false
	if _, err := os.Stat(targetDir); err == nil {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return InstalledRecord{}, fmt.Errorf("备份旧版本插件失败: %w", err)
		}
		hadBackup = true
	}

	if err := os.Rename(pluginRoot, targetDir); err != nil {
		if hadBackup {
			_ = os.Rename(backupDir, targetDir)
		}
		return InstalledRecord{}, fmt.Errorf("安装插件目录失败: %w", err)
	}

	// Post-swap validation: ensure manifest is readable at final path; roll back on error.
	if _, err := LoadManifest(targetDir); err != nil {
		_ = os.RemoveAll(targetDir)
		if hadBackup {
			_ = os.Rename(backupDir, targetDir)
		}
		return InstalledRecord{}, fmt.Errorf("安装后校验失败，已自动回滚: %w", err)
	}

	perms := append([]string(nil), req.GrantedPerms...)
	if !req.EnforceGranted && len(perms) == 0 {
		perms = append([]string(nil), mf.Permissions...)
	}
	rec := InstalledRecord{
		ID:                 mf.ID,
		Version:            mf.Version,
		RegistryID:         req.RegistryID,
		SHA256:             actualSHA,
		GrantedPermissions: perms,
		InstalledAt:        time.Now().UTC().Format(time.RFC3339),
	}

	im := ins.LoadInstalled()
	updated := false
	for i := range im.Plugins {
		if im.Plugins[i].ID == rec.ID {
			im.Plugins[i] = rec
			updated = true
			break
		}
	}
	if !updated {
		im.Plugins = append(im.Plugins, rec)
	}
	if err := ins.saveInstalled(im); err != nil {
		_ = os.RemoveAll(targetDir)
		if hadBackup {
			_ = os.Rename(backupDir, targetDir)
		}
		return InstalledRecord{}, fmt.Errorf("写入已安装清单失败，已回滚: %w", err)
	}

	if hadBackup {
		_ = os.RemoveAll(backupDir)
	}
	if ins.mgr != nil {
		ins.mgr.Reload()
	}
	emit("done", fmt.Sprintf("插件 %s v%s 已安装就绪", mf.Name, mf.Version), 0, 0)
	return rec, nil
}

// Uninstall stops a running plugin, deletes its directory under UserPluginsDir,
// removes it from installed.json, and reloads Manager.
func (ins *Installer) Uninstall(pluginID string) error {
	ins.mu.Lock()
	defer ins.mu.Unlock()

	pluginID = strings.TrimSpace(pluginID)
	if !pluginIDRe.MatchString(pluginID) {
		return fmt.Errorf("invalid plugin ID %q", pluginID)
	}
	if ins.mgr != nil {
		_ = ins.mgr.DetachForSwap(pluginID)
	}
	targetDir := filepath.Join(ins.baseDir, pluginID)
	if err := os.RemoveAll(targetDir); err != nil {
		return err
	}
	im := ins.LoadInstalled()
	kept := im.Plugins[:0]
	for _, r := range im.Plugins {
		if r.ID != pluginID {
			kept = append(kept, r)
		}
	}
	im.Plugins = kept
	if err := ins.saveInstalled(im); err != nil {
		return err
	}
	if ins.mgr != nil {
		ins.mgr.Reload()
	}
	return nil
}

func (ins *Installer) downloadAndHash(ctx context.Context, registryURL, rawURL, tokenRef, dstPath string, onChunk func(written, total int64)) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	var src io.ReadCloser
	var total int64

	if isLocalSourceURL(rawURL) {
		if registryURL != "" && !isLocalSourceURL(registryURL) {
			return "", errors.New("refusing local file artifact from remote registry")
		}
		p, err := fileURLToPath(rawURL)
		if err != nil {
			return "", err
		}
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		if info, err := f.Stat(); err == nil {
			total = info.Size()
		}
		src = f
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(tokenRef) != "" && shouldSendBearerToken(registryURL, rawURL) {
			if tok, err := secrets.Resolve(secrets.ServicePlugins, tokenRef); err == nil && tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
		}
		resp, err := ins.HTTP.Do(req)
		if err != nil {
			return "", err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return "", fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		total = resp.ContentLength
		src = resp.Body
	}
	defer src.Close()

	out, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}
	defer out.Close()

	h := sha256.New()
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxArchiveBytes {
				return "", fmt.Errorf("插件安装包超过 %d MiB 上限", maxArchiveBytes>>20)
			}
			if _, werr := out.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			if onChunk != nil {
				onChunk(written, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func detectArchiveExt(rawURL string) string {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if idx := strings.IndexByte(lower, '?'); idx >= 0 {
		lower = lower[:idx]
	}
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return ".zip"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return ".tar.gz"
	default:
		return ".tar.gz"
	}
}

func extractArchiveSafe(archivePath, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	if strings.HasSuffix(strings.ToLower(archivePath), ".zip") {
		return extractZipSafe(archivePath, dstDir)
	}
	return extractTarGzSafe(archivePath, dstDir)
}

func safeJoinExtract(dstDir, name string) (string, error) {
	cleaned := filepath.Clean(strings.ReplaceAll(name, "\\", "/"))
	if cleaned == "." || cleaned == "" {
		return dstDir, nil
	}
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "../") {
		return "", fmt.Errorf("unsafe archive path %q (path traversal rejected)", name)
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return "", err
	}
	target := filepath.Clean(filepath.Join(absDst, cleaned))
	if target != absDst && !strings.HasPrefix(target, absDst+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe archive path %q escapes destination", name)
	}
	return target, nil
}

func extractTarGzSafe(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	count := 0
	var totalExtracted int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		count++
		if count > maxExtractedEntries {
			return errors.New("archive exceeds maximum entry count")
		}
		target, err := safeJoinExtract(dstDir, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size > maxExtractedFileBytes {
				return fmt.Errorf("archive entry %q exceeds file size limit", hdr.Name)
			}
			remaining := maxTotalExtractedBytes - totalExtracted
			if remaining <= 0 {
				return errors.New("archive exceeds total extracted size limit")
			}
			limit := min(int64(maxExtractedFileBytes), remaining)
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := (os.FileMode(hdr.Mode) & 0o755) | 0o600
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			n, cerr := io.Copy(out, io.LimitReader(tr, limit+1))
			_ = out.Close()
			if cerr != nil {
				return cerr
			}
			if n > limit {
				return fmt.Errorf("archive entry %q exceeds extracted size limit", hdr.Name)
			}
			totalExtracted += n
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("archive contains disallowed link entry %q", hdr.Name)
		}
	}
}

func extractZipSafe(archivePath, dstDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if len(zr.File) > maxExtractedEntries {
		return errors.New("zip exceeds maximum entry count")
	}
	var totalExtracted int64
	for _, zf := range zr.File {
		if zf.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip contains disallowed symlink %q", zf.Name)
		}
		target, err := safeJoinExtract(dstDir, zf.Name)
		if err != nil {
			return err
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		remaining := maxTotalExtractedBytes - totalExtracted
		if remaining <= 0 {
			return errors.New("zip exceeds total extracted size limit")
		}
		limit := min(int64(maxExtractedFileBytes), remaining)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		mode := (zf.Mode() & 0o755) | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, cerr := io.Copy(out, io.LimitReader(rc, limit+1))
		_ = out.Close()
		_ = rc.Close()
		if cerr != nil {
			return cerr
		}
		if n > limit {
			return fmt.Errorf("zip entry %q exceeds extracted size limit", zf.Name)
		}
		totalExtracted += n
	}
	return nil
}

// locateManifestRoot finds gode-plugin.json either directly in extractDir or inside a single top-level folder.
func locateManifestRoot(extractDir string) (string, error) {
	if _, err := os.Stat(filepath.Join(extractDir, ManifestFilename)); err == nil {
		return extractDir, nil
	}
	entries, err := os.ReadDir(extractDir)
	if err != nil {
		return "", err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "__MACOSX" {
			dirs = append(dirs, filepath.Join(extractDir, e.Name()))
		}
	}
	if len(dirs) == 1 {
		if _, err := os.Stat(filepath.Join(dirs[0], ManifestFilename)); err == nil {
			return dirs[0], nil
		}
	}
	return "", fmt.Errorf("插件压缩包根目录缺少 %s", ManifestFilename)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
