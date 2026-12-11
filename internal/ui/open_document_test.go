package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/engine"
)

func documentTestWindow(t *testing.T, root string) *App {
	t.Helper()
	eng, err := engine.New(root, "gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return &App{eng: eng}
}

func TestDocumentWindowMatchesMountedRootsAndFocus(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	nested := filepath.Join(root, "nested module")
	sibling := filepath.Join(parent, "project-old")
	for _, dir := range []string{nested, sibling} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	doc := filepath.Join(nested, "source file.txt")
	outside := filepath.Join(sibling, "outside.txt")
	for _, path := range []string{doc, outside} {
		if err := os.WriteFile(path, []byte("sample"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	broad := documentTestWindow(t, root)
	deep := documentTestWindow(t, nested)
	mounted := documentTestWindow(t, t.TempDir())
	if _, _, err := mounted.eng.AddWorkspaceRoot(nested); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		path    string
		apps    []*App
		focused *App
		want    *App
	}{
		{"most specific wins over focus", doc, []*App{deep, broad}, broad, deep},
		{"secondary root owns document", doc, []*App{broad, mounted}, broad, mounted},
		{"focus breaks tie", doc, []*App{deep, mounted}, mounted, mounted},
		{"focused first stays selected", doc, []*App{mounted, deep}, mounted, mounted},
		{"sibling with shared prefix is outside", outside, []*App{broad, deep}, broad, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := documentWindow(tc.path, tc.apps, tc.focused)
			if app != tc.want || (tc.want != nil && path != tc.path) || (app == nil && path != "") {
				t.Fatalf("documentWindow returned app %p and path %q, want app %p for %q", app, path, tc.want, tc.path)
			}
		})
	}
}

func TestDocumentWindowUsesMountedSpellingForFileAliases(t *testing.T) {
	realDir := t.TempDir()
	aliasDir := filepath.Join(t.TempDir(), "linked project")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Skipf("directory symlink unavailable: %v", err)
	}
	const name = "My File.txt"
	physical := filepath.Join(realDir, name)
	if err := os.WriteFile(physical, []byte("text"), 0644); err != nil {
		t.Fatal(err)
	}
	app := documentTestWindow(t, aliasDir)
	for _, supplied := range []string{physical, filepath.Join(aliasDir, name)} {
		owner, path := documentWindow(supplied, []*App{app}, nil)
		if owner != app || path != filepath.Join(aliasDir, name) {
			t.Fatalf("open %q returned %p, %q; want mounted alias %q", supplied, owner, path, filepath.Join(aliasDir, name))
		}
	}
}

func TestOpenFileInExistingWindowKeepsEditedTab(t *testing.T) {
	app, root := newMediaTestApp(t, nil)
	cleanupTestApp(t, app)
	app.cfg.AutoSaveMode = "off"
	win := &mygo.Window{}
	app.win = win
	lastFocus, prevDisabled := focusWindowFunc, windowSessionDisabled.Swap(true)
	var focused *mygo.Window
	focusWindowFunc = func(w *mygo.Window) { focused = w }
	winRegMu.Lock()
	oldApps, oldOrder, oldFocused := windowApps, windowOrder, lastFocusedWin
	windowApps, windowOrder, lastFocusedWin = map[*mygo.Window]*App{win: app}, []*mygo.Window{win}, nil
	winRegMu.Unlock()
	t.Cleanup(func() {
		winRegMu.Lock()
		windowApps, windowOrder, lastFocusedWin = oldApps, oldOrder, oldFocused
		winRegMu.Unlock()
		focusWindowFunc = lastFocus
		windowSessionDisabled.Store(prevDisabled)
		app.win = nil
	})

	first, second := filepath.Join(root, "draft file.txt"), filepath.Join(root, "other.txt")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("on disk\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if !OpenFileInExistingWindow(first, false) || app.activeAbs != first || focused != win {
		t.Fatal("opening the first document did not select its tab and focus its window")
	}
	tab := app.tabs[first]
	tab.doc.Buffer.Edit(editor.Edit{Start: 0, End: tab.doc.Buffer.Len(), Text: "unsaved changes\n"})
	tab.editor.GoTo(editor.Pos{Line: 0, Col: 5})
	if !OpenFileInExistingWindow(second, false) || app.activeAbs != second || !OpenFileInExistingWindow(first, false) {
		t.Fatal("opening successive documents failed")
	}
	if got := app.currentTab(); got != tab || got.doc.Buffer.String() != "unsaved changes\n" || !got.doc.Buffer.Modified() || got.editor.CursorPos().Col != 5 {
		t.Fatal("reopening the edited document lost its tab, cursor, or unsaved changes")
	}
	if !slices.Equal(app.openOrder, []string{first, second}) {
		t.Fatalf("unexpected tabs after reopening: %v", app.openOrder)
	}
	loose := filepath.Join(t.TempDir(), "loose.txt")
	if err := os.WriteFile(loose, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if !OpenFileInExistingWindow(loose, true) || app.activeAbs != loose || app.eng.RootDir() != root {
		t.Fatal("a loose document should use the focused window without switching its workspace")
	}
}

func TestDocumentWindowPreservesInProjectFileSymlink(t *testing.T) {
	project := t.TempDir()
	external := filepath.Join(t.TempDir(), "source.md")
	if err := os.WriteFile(external, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "linked.md")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	app := documentTestWindow(t, project)
	got, file := documentWindow(link, []*App{app}, app)
	if got != app || file != link {
		t.Fatalf("symlink should open under its existing project: %q", file)
	}
}

func TestDocumentWindowRecognizesCaseAliasesOnInsensitiveVolumes(t *testing.T) {
	parent := t.TempDir()
	project := filepath.Join(parent, "MixedCase")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "mixedcase")
	if _, err := os.Stat(alias); err != nil {
		t.Skip("case-sensitive volume")
	}
	path := filepath.Join(project, "file.go")
	if err := os.WriteFile(path, []byte("package sample"), 0600); err != nil {
		t.Fatal(err)
	}
	app := documentTestWindow(t, alias)
	owner, p := documentWindow(path, []*App{app}, nil)
	if owner != app || p != filepath.Join(alias, "file.go") {
		t.Fatalf("missed aliased root: %q", p)
	}
}
