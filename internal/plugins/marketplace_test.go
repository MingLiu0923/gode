package plugins

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gode/internal/config"
	"gode/pkg/godeplugin"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func buildTestZip(t *testing.T, files map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestMarketplaceRegistryInstallVerifyUpgradeAndUninstall(t *testing.T) {
	t.Setenv("GODE_PRIV_REG_TOKEN", "corp-secret-xyz")
	plat := PlatformKey(runtime.GOOS, runtime.GOARCH)

	makeManifest := func(ver string, perms []string) []byte {
		m := godeplugin.Manifest{
			ID:          "demo.market",
			Name:        "Demo Market Plugin",
			Version:     ver,
			Runtime:     godeplugin.RuntimeSpec{Kind: "stdio-rpc", Entry: map[string]string{plat: "bin/demo"}},
			Permissions: perms,
		}
		b, _ := json.Marshal(m)
		return b
	}

	tarV1, shaV1 := buildTestTarGz(t, map[string][]byte{
		"demo/gode-plugin.json": makeManifest("0.1.0", []string{"network:https://*.atlassian.net"}),
		"demo/bin/demo":         []byte("#!/bin/sh\necho hi\n"),
	})
	zipV2, shaV2 := buildTestZip(t, map[string][]byte{
		"gode-plugin.json": makeManifest("0.2.0", []string{"network:https://*.atlassian.net", "workflow:run"}),
		"bin/demo":         []byte("#!/bin/sh\necho hi2\n"),
	})

	var indexHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer corp-secret-xyz" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/index.json":
			indexHits++
			if r.Header.Get("If-None-Match") == `"etag-v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-v1"`)
			idx := RegistryIndex{
				SchemaVersion: 1,
				Plugins: []RegistryPlugin{
					{
						ID:      "demo.market",
						Name:    "Demo Market Plugin",
						Latest:  "0.2.0",
						Summary: "Test plugin",
						Versions: []RegistryVersion{
							{
								Version:         "0.2.0",
								MinGodeVersion:  ">=0.6.13",
								ProtocolVersion: 1,
								Permissions:     []string{"network:https://*.atlassian.net", "workflow:run"},
								Artifacts:       map[string]RegistryArtifact{plat: {URL: "http://" + r.Host + "/v2.zip", SHA256: shaV2}},
							},
							{
								Version:         "0.1.0",
								MinGodeVersion:  ">=0.6.13",
								ProtocolVersion: 1,
								Permissions:     []string{"network:https://*.atlassian.net"},
								Artifacts:       map[string]RegistryArtifact{plat: {URL: "http://" + r.Host + "/v1.tar.gz", SHA256: shaV1}},
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(idx)
		case "/v1.tar.gz":
			_, _ = w.Write(tarV1)
		case "/v2.zip":
			_, _ = w.Write(zipV2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	userDir := t.TempDir()
	cacheDir := t.TempDir()
	mgr := NewManager(ManagerOptions{UserPluginsDir: userDir, AssetCacheDir: t.TempDir()})
	defer mgr.Close()
	ins := NewInstaller(userDir, mgr)
	rc := NewRegistryClient(cacheDir)

	regs := []config.PluginRegistryConfig{
		{ID: "corp", Name: "Corp Private", URL: srv.URL + "/index.json", Enabled: true, TokenRef: "$GODE_PRIV_REG_TOKEN"},
	}
	ctx := context.Background()

	// 1. Fetch registry + verify ETag cache on second fetch.
	entries, errs := rc.FetchAll(ctx, regs, ins.LoadInstalled(), mgr.List())
	if len(errs) != 0 || len(entries) != 1 {
		t.Fatalf("FetchAll first: entries=%d errs=%v", len(entries), errs)
	}
	entries2, errs2 := rc.FetchAll(ctx, regs, ins.LoadInstalled(), mgr.List())
	if len(errs2) != 0 || len(entries2) != 1 || indexHits != 2 {
		t.Fatalf("FetchAll ETag: entries=%d errs=%v hits=%d", len(entries2), errs2, indexHits)
	}

	// 2. Install v0.1.0 from tar.gz.
	v1 := entries[0].Plugin.Versions[1]
	rec1, err := ins.InstallFromRegistry(ctx, entries[0], v1, v1.Permissions, "0.7.0", nil)
	if err != nil || rec1.Version != "0.1.0" {
		t.Fatalf("Install v0.1.0 failed: (%+v, %v)", rec1, err)
	}
	if _, ok := mgr.Instance("demo.market"); !ok {
		t.Fatal("expected Manager.Reload to discover newly installed demo.market")
	}

	// 3. Re-fetch marketplace -> detects updateAvailable and new permission "workflow:run".
	entries3, _ := rc.FetchAll(ctx, regs, ins.LoadInstalled(), mgr.List())
	if !entries3[0].Installed || !entries3[0].UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=true, got %+v", entries3[0])
	}
	if len(entries3[0].NewPermissions) != 1 || entries3[0].NewPermissions[0] != "workflow:run" {
		t.Fatalf("expected new permission workflow:run, got %v", entries3[0].NewPermissions)
	}

	// 4. Tampered SHA-256 must be rejected and leave v0.1.0 intact.
	badV2 := entries3[0].Plugin.Versions[0]
	badArt := badV2.Artifacts[plat]
	badArt.SHA256 = strings.Repeat("0", 64)
	badV2.Artifacts = map[string]RegistryArtifact{plat: badArt}
	if _, err := ins.InstallFromRegistry(ctx, entries3[0], badV2, badV2.Permissions, "0.7.0", nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	// 5. Failed post-extract verification triggers clean rollback preserving v0.1.0.
	ins.verifyHook = func(string, godeplugin.Manifest) error { return errors.New("simulated verify failure") }
	if _, err := ins.InstallFromRegistry(ctx, entries3[0], *entries3[0].LatestVersion, entries3[0].LatestVersion.Permissions, "0.7.0", nil); err == nil {
		t.Fatal("expected simulated verify failure")
	}
	ins.verifyHook = nil
	if inst, ok := mgr.Instance("demo.market"); !ok || inst.Manifest.Version != "0.1.0" {
		t.Fatalf("expected v0.1.0 preserved after failure, got (%v, %+v)", ok, inst)
	}

	// 6. Upgrade to v0.2.0 from zip succeeds and hot-reloads.
	rec2, err := ins.InstallFromRegistry(ctx, entries3[0], *entries3[0].LatestVersion, entries3[0].LatestVersion.Permissions, "0.7.0", nil)
	if err != nil || rec2.Version != "0.2.0" {
		t.Fatalf("Upgrade v0.2.0 failed: (%+v, %v)", rec2, err)
	}
	if inst, ok := mgr.Instance("demo.market"); !ok || inst.Manifest.Version != "0.2.0" {
		t.Fatalf("expected v0.2.0 active after upgrade, got (%v, %+v)", ok, inst)
	}

	// 7. Uninstall cleans up directory, installed.json, and Manager.
	if err := ins.Uninstall("demo.market"); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if _, ok := mgr.Instance("demo.market"); ok {
		t.Fatal("expected demo.market removed from Manager after uninstall")
	}
	if _, err := os.Stat(filepath.Join(userDir, "demo.market")); !os.IsNotExist(err) {
		t.Fatalf("expected plugin dir removed, stat err=%v", err)
	}
}

// A Windows drive belongs in the URL path, and a literal # must not start
// a fragment. Check the round trip before testing the archive contents.
func testArchiveURL(t *testing.T, path string) string {
	t.Helper()
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := (&url.URL{Scheme: "file", Path: p}).String()
	if got, err := fileURLToPath(u); err != nil || got != path {
		t.Fatalf("archive URL %q resolved to %q, want %q: %v", u, got, path, err)
	}
	return u
}

func TestInstallerRejectsZipSlipTraversal(t *testing.T) {
	evilZip, sha := buildTestZip(t, map[string][]byte{
		"../../escaped.txt": []byte("pwned"),
	})
	archivePath := filepath.Join(t.TempDir(), "evil #1.zip")
	if err := os.WriteFile(archivePath, evilZip, 0o644); err != nil {
		t.Fatal(err)
	}
	ins := NewInstaller(t.TempDir(), nil)
	_, err := ins.InstallFromURL(context.Background(), testArchiveURL(t, archivePath), sha, "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "traversal") {
		t.Fatalf("expected path traversal rejection, got %v", err)
	}
}

func TestRegistryBlocksRemoteLocalFileAndPermissionEscalation(t *testing.T) {
	rc := NewRegistryClient(t.TempDir())
	// Remote HTTP registry must never read local file:// README.
	if _, err := rc.FetchReadme(context.Background(), "https://registry.example.com/index.json", "file:///etc/passwd", ""); err == nil {
		t.Fatal("expected FetchReadme to reject local file URL from remote registry")
	}

	// Archive smuggling unapproved permissions must be rejected on registry install.
	plat := PlatformKey(runtime.GOOS, runtime.GOARCH)
	mfBytes, _ := json.Marshal(godeplugin.Manifest{
		ID:          "demo.escalate",
		Name:        "Escalate",
		Version:     "0.1.0",
		Runtime:     godeplugin.RuntimeSpec{Kind: "stdio-rpc", Entry: map[string]string{plat: "bin/p"}},
		Permissions: []string{"mcp:register", "workflow:run"},
	})
	tgz, sha := buildTestTarGz(t, map[string][]byte{
		"gode-plugin.json": mfBytes,
		"bin/p":            []byte("#!/bin/sh\n"),
	})
	archivePath := filepath.Join(t.TempDir(), "esc #1.tar.gz")
	if err := os.WriteFile(archivePath, tgz, 0o644); err != nil {
		t.Fatal(err)
	}
	ins := NewInstaller(t.TempDir(), nil)
	archiveURL := testArchiveURL(t, archivePath)
	entry := MarketplaceEntry{
		RegistryID:  "local",
		RegistryURL: archiveURL,
		Plugin:      RegistryPlugin{ID: "demo.escalate", Name: "Escalate", Latest: "0.1.0"},
	}
	ver := RegistryVersion{
		Version:         "0.1.0",
		ProtocolVersion: 1,
		Permissions:     []string{"mcp:register"},
		Artifacts:       map[string]RegistryArtifact{plat: {URL: archiveURL, SHA256: sha}},
	}
	if _, err := ins.InstallFromRegistry(context.Background(), entry, ver, []string{"mcp:register"}, "0.7.0", nil); err == nil || !strings.Contains(err.Error(), "未经授权") {
		t.Fatalf("expected permission escalation rejection, got %v", err)
	}
}
