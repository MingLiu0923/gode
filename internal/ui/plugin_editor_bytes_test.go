package ui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"gode/internal/plugins"
	gp "gode/pkg/godeplugin"
)

// A second, opaque format exercises the same file-tab controller without
// any Properties code, text decoding or preview-dependent serialization.
type opaqueProvider struct{}
type opaqueDocument struct {
	source gp.Snapshot
	state  gp.State
}

func (opaqueProvider) Open(_ context.Context, req gp.OpenRequest, src gp.Snapshot) (gp.Session, gp.State, error) {
	if req.Source.Kind != "bytes" || req.Mode != "edit" || req.Source.Name != "data.fixture" {
		return nil, gp.State{}, fmt.Errorf("invalid source: %+v", req.Source)
	}
	doc := &opaqueDocument{source: src, state: gp.State{StateID: "original"}}
	return doc, doc.state, nil
}
func (d *opaqueDocument) View(context.Context, gp.ViewRequest) (gp.ViewResult, error) {
	return gp.ViewResult{Revision: d.state.Revision, ViewVersion: 1, Root: &gp.Node{ID: "apply", Type: "button", Props: gp.NodeProps{Text: "Append marker"}, Events: []string{"activate"}}}, nil
}
func (d *opaqueDocument) Event(_ context.Context, req gp.EventRequest) (gp.EventResult, error) {
	if req.NodeID != "apply" || d.state.Revision != 0 {
		return gp.EventResult{}, fmt.Errorf("unexpected event")
	}
	d.state = gp.State{StateID: "appended", Revision: 1}
	return gp.EventResult{State: d.state, Refresh: "view"}, nil
}
func (d *opaqueDocument) Serialize(_ context.Context, _ uint64, out io.Writer) error {
	if _, err := io.Copy(out, io.NewSectionReader(d.source, 0, d.source.Size())); err != nil {
		return err
	}
	if d.state.Revision == 1 {
		_, err := out.Write([]byte{0, 0xfe, 0x77})
		return err
	}
	return nil
}
func (d *opaqueDocument) Close(context.Context) error { return nil }

func TestHelperOpaqueEditor(t *testing.T) {
	if os.Getenv("GODE_TEST_OPAQUE_EDITOR") != "1" {
		return
	}
	server := gp.NewServer(os.Stdout, gp.BaseHandler{})
	if server.RegisterEditor("opaque", opaqueProvider{}) != nil || server.Serve(context.Background(), os.Stdin) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestFileEditorOpaqueBytes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	size := gp.MaxChunkBytes + 3
	if os.Getenv("GODE_TEST_LARGE_SURFACE") == "1" {
		size = gp.MaxMessageBytes + 3
	}
	src := bytes.Repeat([]byte{0, 255, 0x30, 0x31, 0x0a, 0x0d, 0xc0}, size/7+1)[:size]
	a, dir := newMediaTestApp(t, map[string][]byte{"data.fixture": src})
	a.closePlugins()
	h := &editorHarness{App: a, path: filepath.Join(dir, "data.fixture"), events: make(chan func(), 128)}
	a.testPostUIHook = func(fn func()) { h.events <- fn }
	base := t.TempDir()
	m := plugins.NewManager(plugins.ManagerOptions{UserPluginsDir: base, AssetCacheDir: t.TempDir(), HostCapabilities: plugins.NativeEditorCapabilities()})
	a.plugins.mgr = m
	t.Cleanup(a.closePlugins)
	ins := plugins.NewInstaller(base, m)
	const mf = `{"id":"test.opaque","name":"Opaque","version":"1.0.0","engines":{"protocol":1},"runtime":{"kind":"stdio-rpc","entry":{"any":"program"}},
	"permissions":["document:read","document:write"],"contributes":{"editors":[{"id":"opaque","title":"Opaque bytes","extensions":[".fixture"],"source":"bytes","access":"edit","renderers":[{"kind":"native"}]}]}}`
	path := filepath.Join(t.TempDir(), "opaque.zip")
	sum := writeDirectArchive(t, path, mf, "test")
	if _, err := ins.InstallFromURL(t.Context(), path, sum, "", []string{gp.PermissionDocumentRead, gp.PermissionDocumentWrite}, nil); err != nil {
		t.Fatal(err)
	}
	p, ok := m.Instance("test.opaque")
	if !ok {
		t.Fatal("no opaque editor")
	}
	p.SetTestCommand(os.Args[0], []string{"-test.run=^TestHelperOpaqueEditor$"}, []string{"GODE_TEST_OPAQUE_EDITOR=1"})
	a.chooseFileEditor(h.path, "test.opaque/opaque", false, "")
	tab := h.tabs[h.path]
	if tab == nil || tab.surface == nil {
		t.Fatalf("no binary editor: %s", h.statusMsg)
	}
	e := tab.surface
	h.wait(t, func() bool { return !e.busy })
	if e.session == nil || !tab.doc.Meta().BinaryFile {
		t.Fatalf("binary not opened: %s", h.statusMsg)
	}
	a.fileEditorEvent(tab, 0, "apply", "activate", nil)
	a.saveFileEditor(tab, "", false)
	h.wait(t, func() bool { return !e.busy })
	got, err := os.ReadFile(h.path)
	if err != nil || len(got) != len(src)+3 || !bytes.Equal(got[:size], src) || !bytes.Equal(got[size:], []byte{0, 0xfe, 0x77}) || tab.modified() || !tab.doc.Meta().BinaryFile {
		t.Fatalf("incomplete binary round trip: size=%d expected=%d %v %s", len(got), size+3, err, h.statusMsg)
	}
	a.chooseFileEditor(h.path, "builtin", false, "")
	if err := h.eng.SaveFile(t.Context(), h.path); err == nil {
		t.Fatal("source editor could overwrite binary file")
	}
}
