package plugins

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gode/internal/buildinfo"
	gp "gode/pkg/godeplugin"
)

func testDevInspect(t *testing.T, dir string) *DevelopmentBuild {
	t.Helper()
	b, err := InspectDevelopment(t.Context(), dir, buildinfo.DefaultVersion, DesktopCapabilities(true))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestDevInspectionSnapshotAndContentWatch(t *testing.T) {
	dir, mf := catalogFixture(t, t.TempDir(), "demo.watch", "canvas")
	js := filepath.Join(dir, "ui", "app.js")
	mf.Contributes.Editors[0].Renderers[0].Resources = []string{"ui/app.js"}
	putCatalogManifest(t, dir, mf)
	if err := os.WriteFile(js, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "do-not-run")
	if err := os.WriteFile(filepath.Join(dir, "build.sh"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	first := testDevInspect(t, dir)
	if first.Report.ID != mf.ID || len(first.Report.Digest) != 64 || first.Report.Platform != PlatformKey("", "") || first.Report.Providers[0].Renderer != "webview" {
		t.Fatal(first.Report)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("inspection executed build script")
	}
	var detector StableBuild
	if detector.Observe(first.Report.Digest) || !detector.Observe(first.Report.Digest) || detector.Observe(first.Report.Digest) {
		t.Fatal("not stable or duplicate")
	}
	snap, err := first.stage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()
	if _, err = os.Stat(filepath.Join(snap.dir, "build.sh")); !os.IsNotExist(err) {
		t.Fatal("copied undeclared file")
	}
	if st, err := os.Stat(filepath.Join(snap.dir, "stub")); err != nil || runtime.GOOS != "windows" && (st.Mode().Perm()&0222) != 0 {
		t.Fatal("writable snapshot", err)
	}
	os.WriteFile(js, []byte("two"), 0600)
	second := testDevInspect(t, dir)
	if !second.PagesOnly(first) || second.Report.Digest == first.Report.Digest {
		t.Fatal("same-version page change missed")
	}
	if v, _ := os.ReadFile(filepath.Join(snap.dir, "ui", "app.js")); string(v) != "one" {
		t.Fatal("snapshot changed with source")
	}
	if _, err := first.stage(t.Context()); err == nil {
		t.Fatal("approved digest was not pinned")
	}
	exe := filepath.Join(dir, "stub")
	info, _ := os.Stat(exe)
	os.WriteFile(exe, []byte("another"), 0700)
	os.Chtimes(exe, info.ModTime(), info.ModTime())
	third := testDevInspect(t, dir)
	if third.PagesOnly(second) || third.Report.Digest == second.Report.Digest {
		t.Fatal("same-size executable replacement missed")
	}
	if detector.Observe(second.Report.Digest) || detector.Observe(third.Report.Digest) || !detector.Observe(third.Report.Digest) {
		t.Fatal("transient build leaked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := InspectDevelopment(ctx, dir, "dev", nil); err == nil {
		t.Fatal("canceled scan")
	}
}
func TestDevValidationAndGrants(t *testing.T) {
	dir, mf := catalogFixture(t, t.TempDir(), "demo.dev", "canvas")
	b, err := InspectDevelopment(t.Context(), dir, "dev", DesktopCapabilities(false))
	if err != nil || b.Report.Compatible || !slices.Contains(b.Report.Providers[0].Missing, gp.CapabilityWebView) {
		t.Fatal(b, err)
	}
	mf.Contributes.Editors[0].Renderers = append(mf.Contributes.Editors[0].Renderers, gp.RendererSpec{Kind: "native"})
	putCatalogManifest(t, dir, mf)
	b, err = InspectDevelopment(t.Context(), dir, "dev", DesktopCapabilities(false))
	if err != nil || !b.Report.Compatible || b.Report.Providers[0].Renderer != "native" {
		t.Fatal(err)
	}
	grant := b.Approve(false)
	if !grant.Allows(b) || !grant.Follows(b) || grant.Debug {
		t.Fatal("initial grant mismatch")
	}
	other, _ := catalogFixture(t, t.TempDir(), "demo.dev", "canvas")
	if grant.Follows(testDevInspect(t, other)) {
		t.Fatal("grant applied to different directory")
	}
	mf.Permissions = append(mf.Permissions, "workspace:read")
	putCatalogManifest(t, dir, mf)
	next := testDevInspect(t, dir)
	if grant.Follows(next) || grant.Allows(next) {
		t.Fatal("permission expansion allowed")
	}
	if got := grant.Added(next); !slices.Equal(got, []string{"workspace:read"}) {
		t.Fatal(got)
	}
	if err = os.Remove(filepath.Join(dir, "stub")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("ui/index.html", filepath.Join(dir, "stub")); err != nil {
		t.Skip(err)
	}
	if _, err = InspectDevelopment(t.Context(), dir, "dev", DesktopCapabilities(true)); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatal("linked binary or leaked path", err)
	}
}

func TestDevRejectsUnsafeReportMetadata(t *testing.T) {
	dir, mf := catalogFixture(t, t.TempDir(), "demo.redact", "canvas")
	for _, v := range []string{"/Users/example/secret", "https://example.org?q=secret", "0.1.0\u202ehidden"} {
		mf.Version = v
		putCatalogManifest(t, dir, mf)
		if _, err := InspectDevelopment(t.Context(), dir, "dev", DesktopCapabilities(true)); err == nil || strings.Contains(err.Error(), v) {
			t.Fatal("unsafe field in diagnostics", err)
		}
	}
}

func TestDevPartialCompatibility(t *testing.T) {
	dir, mf := catalogFixture(t, t.TempDir(), "demo.mixed", "canvas")
	second := mf.Contributes.Editors[0]
	second.ID = "nativeform"
	second.Extensions = []string{".trial"}
	second.Renderers = []gp.RendererSpec{{Kind: "native"}}
	mf.Contributes.Editors = append(mf.Contributes.Editors, second)
	putCatalogManifest(t, dir, mf)
	b, err := InspectDevelopment(t.Context(), dir, "dev", DesktopCapabilities(false))
	if err != nil || !b.Report.Compatible || b.Report.Providers[0].Renderer != "" || b.Report.Providers[1].Renderer != "native" {
		t.Fatal("unsupported optional editor disabled independent native form", err)
	}
}

func TestDevLegacyGrantCanBeRefused(t *testing.T) {
	dir := t.TempDir()
	writeFakePluginManifest(t, dir, "legacy.local")
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), AssetCacheDir: t.TempDir(), DevDirs: []string{dir}, ExtensionGrants: func(string, PluginSource, gp.Manifest) ([]string, bool) { return nil, false }})
	defer m.Close()
	if p := m.snapshot().plugins["legacy.local"]; p == nil || p.trusted || len(p.permissions) != 0 {
		t.Fatal("legacy dev directory ignored an explicit denial")
	}
}

func TestDevDirectoryDoesNotAutoActivateLegacyContributions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "legacy.tools")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	mf := gp.Manifest{ID: "legacy.tools", Name: "Test", Version: "1.0.0", Runtime: gp.RuntimeSpec{Kind: "declarative"},
		Contributes: gp.ContributesSpec{SidebarViews: []gp.SidebarViewContribution{{ID: "one", Title: "Demo"}}, Commands: []gp.CommandContribution{{ID: "act", Title: "Run"}}}}
	putCatalogManifest(t, dir, mf)
	m := NewManager(ManagerOptions{UserPluginsDir: t.TempDir(), AssetCacheDir: t.TempDir(), DevDirs: []string{root}})
	defer m.Close()
	inert := func() {
		t.Helper()
		if len(m.SidebarContributions()) != 0 || len(m.CommandEntries()) != 0 {
			t.Fatal("unapproved directory exposed tools")
		}
		if inst, ok := m.Instance(mf.ID); !ok || inst.EnsureStarted(t.Context()) == nil {
			t.Fatal("unapproved activation")
		}
	}
	inert()
	b := testDevInspect(t, dir)
	publishDev(t, beginDev(t, m, b, false))
	if len(m.SidebarContributions()) != 1 || len(m.CommandEntries()) != 1 {
		t.Fatal("approved declaration missing")
	}
	if err := m.EndDevelopment(mf.ID); err != nil {
		t.Fatal(err)
	}
	inert()
}
