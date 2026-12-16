package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/plugins"
	gp "gode/pkg/godeplugin"
)

// Optional cross-repository acceptance. Both variables must refer to a
// trusted local build. No plugin code or .drawing handler is linked into Gode.
func installedCanvas(t *testing.T, web bool) (*gridArchive, []byte) {
	t.Helper()
	pkg, sample := os.Getenv("GODE_TEST_CANVAS_PLUGIN"), os.Getenv("GODE_TEST_CANVAS_SAMPLE")
	if pkg == "" || sample == "" {
		t.Skip("set GODE_TEST_CANVAS_PLUGIN and GODE_TEST_CANVAS_SAMPLE")
	}
	src, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, dir := newMediaTestApp(t, map[string][]byte{"sample.drawing": src, "separate.drawing": src, "start.txt": []byte("local")})
	t.Cleanup(a.closePlugins)
	path := filepath.Join(dir, "sample.drawing")
	h := &editorHarness{App: a, path: path, events: make(chan func(), 256)}
	a.testPostUIHook = func(f func()) { h.events <- f }
	a.closePlugins()
	a.syncPluginConfigSnapshot()
	mgr := plugins.NewManager(plugins.ManagerOptions{HostCapabilities: plugins.DesktopCapabilities(web), ConfigProvider: appPluginConfigProvider{st: &a.plugins}, PostNotification: a.postUI, OnInvalidate: a.invalidateSurface})
	a.plugins.mgr = mgr
	ins := plugins.NewInstaller(mgr.UserPluginsDir(), mgr)
	a.plugins.installer = ins
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	_, err = ins.InstallFromURL(t.Context(), pkg, hash, "", nil, nil)
	var prompt *plugins.ExtensionApprovalRequired
	if !errors.As(err, &prompt) || prompt.PluginID != "gode.canvas" || prompt.SHA256 != hash || !slices.Equal(prompt.Permissions, []string{"document:read", "document:write", "ui:webview", "workspace:read", "storage:read-write"}) {
		t.Fatalf("wrong approval %v %v", err, prompt)
	}
	rec, err := ins.InstallFromURL(t.Context(), pkg, hash, "", prompt.Permissions, nil)
	if err != nil || len(rec.WebDigest) != 64 {
		t.Fatalf("%v %v", rec, err)
	}
	peer, ok := mgr.Instance("gode.canvas")
	if !ok {
		t.Fatal(mgr.Registry().Diagnostics())
	}
	if state, _ := peer.State(); state != plugins.StateStopped {
		t.Fatal("eager startup on install")
	}
	a.showBottom = false
	a.ai.show = false
	a.openFileTab(filepath.Join(dir, "start.txt"))
	return &gridArchive{editorHarness: h, tt: ui.NewTester(a.view, 1340, 800), path: path}, src
}

func canvasShot(t *testing.T, h *gridArchive, name string) {
	if dir := os.Getenv("GODE_TEST_CANVAS_SCREENSHOTS"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		h.tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, h.tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCanvasArchiveNativeFallbackAndPanelPicker(t *testing.T) {
	h, src := installedCanvas(t, false)
	h.openFilePreview(h.path)
	h.tt.Frame()
	if h.tabs[h.path].surface != nil {
		t.Fatal("preview silently handed off")
	}
	// The provisional tab and file tree item have identical labels.
	h.requestCloseTab(h.path)
	h.tt.Frame()
	if err := h.tt.RightClick("sample.drawing"); err != nil {
		t.Fatal(err)
	}
	h.click(t, "在画布中打开 · gode.canvas")
	h.wait(t, func() bool {
		h.tab = h.tabs[h.path]
		return h.tab != nil && h.tab.surface != nil && !h.tab.surface.busy
	})
	h.settle(t)
	e := h.tab.surface
	if e.session.Renderer() != "native" || e.session.WebResources() != nil || e.readOnly {
		t.Fatal("native renderer not selected")
	}
	if !h.tt.HasText("接收订单") {
		t.Fatal("missing native data", h.tt.Texts())
	}
	h.click(t, "节点名称")
	h.tt.Command("selectAll")
	h.tt.Type("本地编辑")
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	onDisk, err := os.ReadFile(h.path)
	if err != nil || !bytes.Contains(onDisk, []byte("本地编辑")) || h.tab.modified() {
		t.Fatal("native save failed", h.statusMsg, h.tt.Texts())
	}
	h.tt.Key(ui.Cmd, ui.KeyZ)
	h.settle(t)
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	if got, _ := os.ReadFile(h.path); !bytes.Equal(got, src) {
		t.Fatal("undo did not restore original")
	}
	h.click(t, "项目画布")
	var panel *surfacePanel
	h.wait(t, func() bool {
		panel = h.plugins.panels["gode.canvas/library"]
		return panel != nil && !panel.tab.surface.busy
	})
	h.tt.Frame()
	h.click(t, "工作区根目录")
	h.wait(t, func() bool { return !panel.tab.surface.busy })
	h.tt.Frame()
	if panel.tab.doc != nil || !h.tt.HasText(filepath.Base(filepath.Dir(h.path))+"   ›") {
		t.Fatal("missing root or file leak", h.tt.Texts())
	}
	canvasShot(t, h, "native")
	selected := filepath.Join(filepath.Dir(h.path), "separate.drawing")
	h.plugins.pickForTest = func(ctx context.Context, filters []string) (string, error) {
		if !slices.Equal(filters, []string{".drawing"}) {
			return "", errors.New("invalid filter")
		}
		return selected, nil
	}
	h.click(t, "只读打开画布…")
	h.wait(t, func() bool { tab := h.tabs[selected]; return tab != nil && tab.surface != nil && !tab.surface.busy })
	if !h.tabs[selected].surface.readOnly || h.eng.EditorFileOwned(selected) {
		t.Fatal("workspace picker granted write access")
	}
	h.tt.Frame()
	if h.tt.HasText("添加节点") {
		t.Fatal("read-only user offered edits")
	}
	h.releaseFileEditors("gode.canvas")
	if err := h.plugins.installer.Uninstall("gode.canvas"); err != nil {
		t.Fatal(err)
	}
	if len(h.plugins.mgr.Registry().MatchEditors(h.path)) != 0 || len(h.plugins.panels) != 0 {
		t.Fatal("uninstall left active surfaces")
	}
}

func TestCanvasArchivePageStateAndPackageIntegrity(t *testing.T) {
	h, src := installedCanvas(t, true)
	mgr := h.plugins.mgr
	ref := mgr.Registry().MatchEditors(h.path)[0].ExtensionRef
	ctx := t.Context()
	s, err := mgr.OpenEditor(ctx, ref, h.path, src, false)
	if err != nil {
		t.Fatal(err)
	}
	files := s.WebResources()
	if files == nil || files.Entry() != "ui/index.html" {
		t.Fatal("no verified page")
	}
	if _, _, ok := files.Lookup("gode-plugin.json"); ok {
		t.Fatal("manifest accessible to page")
	}
	for _, name := range []string{"ui/index.html", "ui/canvas.js", "ui/canvas.css"} {
		if data, _, ok := files.Lookup(name); !ok || len(data) == 0 {
			t.Fatal(name)
		}
	}
	for _, view := range []string{"main", "split"} {
		v, err := s.View(ctx, view)
		if err != nil || v.Root.Type != "webview" || !bytes.Contains(v.Root.Props.Data, []byte("接收订单")) {
			t.Fatal("missing page", err)
		}
	}
	event := gp.EventRequest{ViewID: "main", ViewVersion: 1, NodeID: "page", Type: "message", Payload: json.RawMessage(`{"op":"move","id":"start","x":177,"y":220}`)}
	if _, err = s.Event(ctx, event); err != nil {
		t.Fatal(err)
	}
	event.ViewID = "split"
	if _, err = s.Event(ctx, event); err == nil {
		t.Fatal("stale split overwrote changed model")
	}
	if v, err := s.View(ctx, "split"); err != nil || !bytes.Contains(v.Root.Props.Data, []byte(`"x":177`)) {
		t.Fatal("split not updated", err)
	}
	if ok, err := s.Write(ctx, "save", func(buf []byte) error {
		if !strings.Contains(string(buf), `"x": 177`) {
			return errors.New("page edit lost")
		}
		return nil
	}); !ok || err != nil {
		t.Fatal(err)
	}
	s.Close(ctx, "done")
	if s.WebResources() != nil {
		t.Fatal("closed view retained access")
	}
	if err = os.WriteFile(filepath.Join(mgr.UserPluginsDir(), ref.PluginID, "ui", "canvas.js"), []byte("modified after approval"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr.Reload()
	next := mgr.Registry().MatchEditors(h.path)[0].ExtensionRef
	if next.Generation == ref.Generation {
		t.Fatal("asset replacement not detected")
	}
	ro, err := mgr.OpenEditor(ctx, next, h.path, src, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close(ctx, "clean")
	if ro.Renderer() != "native" || !ro.ReadOnly() {
		t.Fatal("changed assets selected")
	}
}
