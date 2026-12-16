package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/plugins"
	gp "gode/pkg/godeplugin"
)

// Set GODE_TEST_GRID_PLUGIN to a local archive built by the independent
// gode-plugins checkout. Exercise installation, stdio and real native input
// without introducing a build dependency on that repository.
const spreadsheetID = "gode.spreadsheet/delimited"
const gridExample = "\ufeffcode,item,qty,notes\r\n001,Tea,2,\"Green, loose leaf\"\r\n002,Coffee,10,\"Shelf \"\"B\"\"\"\r\n003,桂花茶,01,\"第一行\r\n第二行\"\r\n004,Cocoa,,\r\n"

type gridArchive struct {
	*editorHarness
	tab    *editorTab
	tt     *ui.Tester
	path   string
	builds int
}

func newGridArchive(t *testing.T, name string, src []byte) *gridArchive {
	t.Helper()
	archive := os.Getenv("GODE_TEST_GRID_PLUGIN")
	if archive == "" {
		t.Skip("set GODE_TEST_GRID_PLUGIN to a locally built spreadsheet plugin")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, root := newMediaTestApp(t, map[string][]byte{"a.txt": []byte("start\n"), name: src})
	t.Cleanup(a.closePlugins)
	path := filepath.Join(root, name)
	h := &editorHarness{App: a, path: path, events: make(chan func(), 256)}
	a.testPostUIHook = func(f func()) { h.events <- f }
	a.cfg.Plugins.Registries = nil
	a.showBottom = false
	a.ai.show = false
	a.openFileTab(filepath.Join(root, "a.txt"))
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	ins := a.plugins.installer
	_, err = ins.InstallFromURL(t.Context(), archive, sum, "", nil, nil)
	var prompt *plugins.ExtensionApprovalRequired
	if !errors.As(err, &prompt) || prompt.PluginID != "gode.spreadsheet" || prompt.SHA256 != sum || !slices.Equal(prompt.Permissions, []string{gp.PermissionDocumentRead, gp.PermissionDocumentWrite}) {
		t.Fatalf("wrong approval request: %+v %v", prompt, err)
	}
	if _, err := ins.InstallFromURL(t.Context(), archive, sum, "", prompt.Permissions, nil); err != nil {
		t.Fatal(err)
	}
	if p, ok := a.plugins.mgr.Instance(prompt.PluginID); !ok {
		t.Fatal("plugin not registered")
	} else if state, _ := p.State(); state != plugins.StateStopped {
		t.Fatal("installer started the plugin")
	}
	grid := &gridArchive{editorHarness: h, path: path}
	grid.tt = ui.NewTester(func(c *ui.Context) {
		grid.builds++
		a.view(c)
	}, 1340, 760)
	return grid
}

func (h *gridArchive) open(t *testing.T, ro bool) {
	t.Helper()
	h.chooseFileEditor(h.path, spreadsheetID, ro, "")
	h.tab = h.tabs[h.path]
	h.settle(t)
}

func (h *gridArchive) settle(t *testing.T) {
	t.Helper()
	timer := time.NewTimer(18 * time.Second)
	defer timer.Stop()
	for {
		h.tt.Frame()
		if h.tab == nil || h.tab.surface == nil {
			t.Fatalf("no grid: %s", h.statusMsg)
		}
		e := h.tab.surface
		busy := e.busy
		for _, v := range e.views {
			pager := v.controls.pager
			if pager != nil && (len(pager.reads) > 0 || pager.batch != nil) {
				busy = true
			}
		}
		if !busy {
			if e.problem != "" {
				t.Fatalf("surface problem: %s", e.problem)
			}
			return
		}
		select {
		case f := <-h.events:
			f()
		case <-timer.C:
			t.Fatalf("grid did not settle: %s", h.statusMsg)
		}
	}
}

func (h *gridArchive) source(t *testing.T, pane int) *gridSource {
	t.Helper()
	g := h.tab.surface.views[pane].controls.pager
	if g == nil || g.sources["sheet"] == nil {
		t.Fatalf("missing grid %d: %s", pane, h.statusMsg)
	}
	s := g.sources["sheet"]
	if !s.ready || s.Problem() != nil {
		t.Fatalf("grid not ready %+v %v", s.visible, s.Problem())
	}
	return s
}
func (h *gridArchive) value(t *testing.T, pane, row, col int, want string) {
	t.Helper()
	s := h.source(t, pane)
	if _, cell, ok := s.Cell(row, col); !ok || cell.Value != want {
		t.Fatalf("pane %d %d,%d: got %q want %q (%s)", pane, row, col, cell.Value, want, h.statusMsg)
	}
}
func (h *gridArchive) click(t *testing.T, label string) {
	t.Helper()
	if err := h.tt.Click(label); err != nil {
		t.Fatalf("click %s: %v", label, err)
	}
}
func (h *gridArchive) point(t *testing.T, label string) (float32, float32) {
	t.Helper()
	r, ok := h.tt.Find(label)
	if !ok {
		t.Fatalf("no cell %s on screen: %v", label, h.tt.Texts())
	}
	return r.X + r.W/2, r.Y + r.H/2
}

func TestSpreadsheetArchiveSortedPasteAndHistory(t *testing.T) {
	h := newGridArchive(t, "inventory.csv", []byte(gridExample))
	h.openFilePreview(h.path)
	h.tt.Frame()
	if h.tabs[h.path].surface != nil {
		t.Fatal("provisional preview launched plugin")
	}
	// Exercise the file's context menu, not a test-only registry override.
	if err := h.tt.RightClick("inventory.csv"); err != nil {
		t.Fatal(err)
	}
	x, y := h.point(t, h.tr("打开方式", "Open With"))
	h.tt.Move(x, y)
	h.tt.Advance(450 * time.Millisecond)
	h.click(t, "分隔文本表格 · gode.spreadsheet")
	h.tab = h.tabs[h.path]
	h.settle(t)
	g := h.source(t, 0)
	if g.rows != 4 || g.cols != 4 || !h.tt.HasText("Green, loose leaf") {
		t.Fatalf("render: %v", h.tt.Texts())
	}
	if !h.tt.HasText(h.tr("4 行 × 4 列", "4 rows × 4 columns")) || h.tt.HasText("1:1") {
		t.Fatal("status bar exposes a hidden text caret or omits the active grid shape")
	}
	h.click(t, "item")
	h.settle(t)
	h.value(t, 0, 0, 1, "Cocoa")
	if h.tab.modified() || h.tab.surface.state.Revision != 0 {
		t.Fatal("sort dirtied document")
	}
	x, y = h.point(t, "C1")
	h.tt.ClickAt(x, y)
	h.tt.ClickAt(x, y)
	h.tt.Command("selectAll")
	h.tt.Type("009")
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	h.value(t, 0, 0, 2, "009")
	first := strings.Replace(gridExample, "004,Cocoa,,", "004,Cocoa,009,", 1)
	if got, _ := os.ReadFile(h.path); string(got) != first || h.tab.modified() {
		t.Fatalf("sorted write changed wrong bytes: %q", got)
	}
	h.tt.Advance(time.Second)
	h.tt.ClickAt(x, y)
	h.tt.SetClipboard("008\t=1+2\r\n0001234567890123456789\t茶, 咖啡")
	h.tt.Command("paste")
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	second := strings.Replace(first, "004,Cocoa,009,", "004,Cocoa,008,=1+2", 1)
	second = strings.Replace(second, "002,Coffee,10,\"Shelf \"\"B\"\"\"", "002,Coffee,0001234567890123456789,\"茶, 咖啡\"", 1)
	if got, _ := os.ReadFile(h.path); string(got) != second || h.tab.modified() || h.tab.surface.state.Revision != 2 {
		t.Fatalf("paste or save lost data: %q %+v", got, h.tab.surface.state)
	}
	h.tt.Key(ui.Cmd, ui.KeyZ)
	h.settle(t)
	h.value(t, 0, 0, 2, "009")
	h.value(t, 0, 1, 2, "10")
	if !h.tab.modified() || !h.tab.surface.state.CanRedo {
		t.Fatal("paste not one undo step")
	}
	rec, err := h.tab.surface.file.Recovery()
	if err != nil || rec == nil || string(rec.Data) != first {
		t.Fatalf("bad recovery after undo: %v", err)
	}
	h.tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	h.settle(t)
	if h.tab.modified() {
		t.Fatal("redo did not reach save point")
	}
	h.tt.Advance(time.Second) // start a new click, not a double-click
	h.tt.SetClipboard("before copy")
	h.tt.ClickAt(x, y)
	h.tt.Key(ui.Shift, ui.KeyRight)
	h.tt.Key(ui.Shift, ui.KeyDown)
	h.tt.Command("copy")
	h.settle(t)
	if h.tt.Clipboard() != "008\t=1+2\n0001234567890123456789\t茶, 咖啡" {
		t.Fatalf("clipboard = %q", h.tt.Clipboard())
	}
	h.openInSplit(h.path)
	h.settle(t)
	h.value(t, 1, 0, 1, "Tea")
	h.value(t, 1, 3, 2, "008")
	h.value(t, 0, 0, 1, "Cocoa")
	h.click(t, h.tr("筛选", "Filter"))
	h.tt.Type("coffee")
	h.tt.Key(0, ui.KeyEnter)
	h.settle(t)
	if h.source(t, 0).rows != 1 || h.source(t, 1).rows != 4 || h.tab.modified() {
		t.Fatal("view filter leaked across split or modified document")
	}
	h.value(t, 0, 0, 1, "Coffee")
	h.chooseFileEditor(h.path, "builtin", false, "")
	if h.tab.surface != nil || h.eng.EditorFileOwned(h.path) {
		t.Fatal("writer survived source handoff")
	}
	if err := h.plugins.installer.Uninstall("gode.spreadsheet"); err != nil {
		t.Fatal(err)
	}
}

func TestSpreadsheetArchiveReadOnlyAndStructure(t *testing.T) {
	const source = "sku\tstock\n00012\t100\n00004\t20"
	h := newGridArchive(t, "stock.tsv", []byte(source))
	h.open(t, true)
	h.click(t, "sku")
	h.settle(t)
	h.value(t, 0, 0, 0, "00004")
	h.tt.Type("bad")
	h.tt.SetClipboard("bad")
	h.tt.Command("paste")
	h.settle(t)
	if h.tab.modified() || !h.tab.surface.readOnly {
		t.Fatal("read-only view acquired editing rights")
	}
	h.open(t, false)
	h.click(t, h.tr("表格操作", "Grid actions"))
	h.click(t, h.tr("在下方插入行", "Insert row below"))
	h.settle(t)
	if h.source(t, 0).rows != 3 {
		t.Fatal("failed to insert row")
	}
	h.click(t, h.tr("表格操作", "Grid actions"))
	h.click(t, h.tr("在右侧插入列", "Insert column right"))
	h.settle(t)
	if h.source(t, 0).cols != 3 {
		t.Fatal("failed to insert column")
	}
	h.tt.Key(ui.Cmd, ui.KeyZ)
	h.settle(t)
	h.tt.Key(ui.Cmd, ui.KeyZ)
	h.settle(t)
	if h.tab.modified() || h.source(t, 0).rows != 2 || h.source(t, 0).cols != 2 {
		t.Fatal("undo structure")
	}
	x, y := h.point(t, "B2")
	h.tt.ClickAt(x, y)
	h.tt.Type("000007")
	h.tt.Key(ui.Cmd, ui.KeyW)
	h.tt.Frame()
	if !h.dirtyCloseOpen {
		t.Fatal("draft silently closed")
	}
	h.click(t, h.tr("保存并关闭", "Save & Close"))
	e := h.tab.surface
	h.wait(t, func() bool { return !e.busy })
	if got, _ := os.ReadFile(h.path); string(got) != "sku\tstock\n00012\t100\n00004\t000007" || h.tabs[h.path] != nil {
		t.Fatalf("tsv save & close: %q %s", got, h.statusMsg)
	}
}

func TestSpreadsheetArchiveSparseScroll(t *testing.T) {
	runSpreadsheetArchiveSparseScroll(t, 0, false)
}

func TestSpreadsheetArchiveSparseScrollPaced(t *testing.T) {
	runSpreadsheetArchiveSparseScroll(t, time.Second/60, false)
}

func TestSpreadsheetArchiveSparseScrollFromEnd(t *testing.T) {
	runSpreadsheetArchiveSparseScroll(t, time.Second/60, true)
}

func runSpreadsheetArchiveSparseScroll(t *testing.T, tick time.Duration, fromEnd bool) {
	t.Helper()
	if os.Getenv("GODE_TEST_GRID_PERF") != "1" {
		t.Skip("set GODE_TEST_GRID_PERF=1 for the 100k x 100 scroll run")
	}
	if os.Getenv("GODE_TEST_GRID_PLUGIN") == "" {
		t.Fatal("set GODE_TEST_GRID_PLUGIN to the local spreadsheet archive for the performance run")
	}
	var data bytes.Buffer
	for i := range 100 {
		if i != 0 {
			data.WriteByte(',')
		}
		fmt.Fprintf(&data, "Field %d", i+1)
	}
	for i := range 100000 {
		data.WriteByte('\n')
		data.WriteString(strconv.Itoa(i))
		data.WriteString(strings.Repeat(",", 99))
		data.WriteString("end")
	}
	h := newGridArchive(t, "large.csv", data.Bytes())
	start := time.Now()
	h.open(t, false)
	h.value(t, 0, 0, 0, "0")
	g := h.source(t, 0)
	first := time.Since(start)
	x, y := h.point(t, "B3")
	direction := 1
	if fromEnd {
		// Also exercise the far end of the scroll extent, not just the
		// first thousand rows. Do not charge the initial jump to scrolling.
		h.tt.Key(ui.Cmd, ui.KeyEnd)
		h.settle(t)
		h.value(t, 0, 99999, 99, "end")
		direction = -1
	}
	origin := g.visible
	peakPages := 0
	var frames, wall [240]time.Duration
	const budget = 16*time.Millisecond + 700*time.Microsecond
	overBudget := 0
	type scrollStep struct {
		builds, queries, row, col int
	}
	var steps [len(frames)]scrollStep
	for i := range frames {
		// Keep the original fixed-clock test. The companion run also lets
		// outstanding transitions progress between touchpad events. The
		// virtual inter-event interval is not time spent handling input.
		if tick != 0 {
			h.tt.Advance(tick)
		}
		prev := g.visible
		builds, queries := h.builds, g.g.started
		start = time.Now()
		h.tt.Scroll(x, y, float32(29*direction), float32(117*direction))
		frames[i] = time.Since(start)
		// Measure only the input itself. New data is allowed to request a
		// second render after the asynchronous query returns.
		steps[i] = scrollStep{h.builds - builds, g.g.started - queries, g.visible.row, g.visible.col}
		// Scroll already builds the frame. Only wait for a second render
		// if this turn actually requested new pages from the child.
		if len(g.g.reads) > 0 {
			h.wait(t, func() bool { return len(g.g.reads) == 0 })
			h.tt.Frame()
		}
		wall[i] = time.Since(start)
		if frames[i] >= budget {
			overBudget++
		}
		if (g.visible.row-prev.row)*direction <= 0 {
			t.Fatalf("no scroll at %d: %+v", i, g.visible)
		}
		id, _, ok := g.Cell(g.visible.row, g.visible.col)
		if !ok || id != "r"+strconv.Itoa(g.visible.row+1) {
			t.Fatalf("missing or stale cell at %d: %s", i, id)
		}
		peakPages = max(peakPages, len(g.pages))
	}
	// Preserve individual long inputs before sorting. Logging during
	// playback would itself affect the next frame's timing.
	inputBuilds := 0
	for i, step := range steps {
		inputBuilds += step.builds
		if step.builds != 1 {
			t.Errorf("scroll %d: got %d builds for a single input, want 1", i+1, step.builds)
		}
		if frames[i] >= budget {
			t.Logf("scroll %d: origin=(%d,%d) input=%v settled=%v builds=%d queries=%d", i+1, step.row, step.col, frames[i], wall[i], step.builds, step.queries)
		}
	}
	t.Logf("%d input builds for %d scrolls", inputBuilds, len(steps))
	slices.Sort(frames[:])
	slices.Sort(wall[:])
	if peakPages > gridCacheLimit || g.g.peak > gridPendingLimit || g.g.started > 72 ||
		(g.visible.col-origin.col)*direction < 40 || (g.visible.row-origin.row)*direction < 900 {
		t.Fatalf("unbounded or static grid: %d cached, %d started, peak %d, %+v", peakPages, g.g.started, g.g.peak, g.visible)
	}
	wireBytes := 0
	for _, p := range g.pages {
		encoded, err := json.Marshal(p.data)
		if err != nil {
			t.Fatal(err)
		}
		wireBytes += len(encoded)
	}
	// Nearest-rank P95 for this run, never averaged across runs.
	p95, last := (len(frames)*95+99)/100-1, len(frames)-1
	t.Logf("100000 x 100, %d scrolls, first interactive %v, handling p95/max %v/%v, settled p95/max %v/%v, page queries %d, canceled %d (%.1f%%), peak pages %d, cached JSON %d bytes, peak requests %d, last viewport %+v, clock step %v, at or above %v: %d", len(frames), first, frames[p95], frames[last], wall[p95], wall[last], g.g.started, g.g.canceled, 100*float64(g.g.canceled)/float64(max(g.g.started, 1)), peakPages, wireBytes, g.g.peak, g.visible, tick, budget, overBudget)
	if frames[p95] >= budget {
		t.Errorf("scroll handling P95 %v must be below %v (%d/%d slow inputs)", frames[p95], budget, overBudget, len(frames))
	}
}

func TestSpreadsheetArchiveFullPasteAndCancelCopy(t *testing.T) {
	var original, expected, clip strings.Builder
	header := strings.Repeat("v,", 99) + "v\r\n"
	original.WriteString(header)
	expected.WriteString(header)
	for i := range 100 {
		original.WriteString(strings.Repeat(",", 99) + "\r\n")
		for j := range 100 {
			if j > 0 {
				clip.WriteByte('\t')
				expected.WriteByte(',')
			}
			value := fmt.Sprintf("%03d:%03d", i, j)
			expected.WriteString(value)
			clip.WriteString(value)
		}
		expected.WriteString("\r\n")
		clip.WriteByte('\n')
	}
	h := newGridArchive(t, "batch.csv", []byte(original.String()))
	h.open(t, false)
	s := h.source(t, 0)
	if !s.writable {
		t.Fatal("freshly opened grid cannot paste")
	}
	h.tt.SetClipboard(clip.String())
	h.tt.Command("paste")
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	if got, _ := os.ReadFile(h.path); string(got) != expected.String() || h.tab.surface.state.Revision != 1 || h.tab.modified() {
		t.Fatalf("10,000-cell paste did not commit as one edit. revision %d, size %d, status %s", h.tab.surface.state.Revision, len(got), h.statusMsg)
	}
	h.tt.Key(ui.Cmd, ui.KeyZ)
	h.settle(t)
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	if got, _ := os.ReadFile(h.path); string(got) != original.String() {
		t.Fatal("single undo did not restore all 10,000 cells")
	}
	h.tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	h.settle(t)
	h.tt.SetClipboard("unchanged")
	if err := s.Copy(0, 0, 100, 100); err != nil {
		t.Fatal(err)
	}
	h.openFileTab(filepath.Join(filepath.Dir(h.path), "a.txt"))
	h.tt.Frame()
	h.wait(t, func() bool { return !h.tab.surface.busy })
	if h.tt.Clipboard() != "unchanged" {
		t.Fatal("inactive pane overwrote the clipboard")
	}
}

func TestSpreadsheetArchiveRejectsBrokenInput(t *testing.T) {
	const broken = "key,value\nA,\"incomplete\n"
	h := newGridArchive(t, "broken.csv", []byte(broken))
	h.chooseFileEditor(h.path, spreadsheetID, false, "")
	h.tab = h.tabs[h.path]
	h.wait(t, func() bool { return h.tab.surface == nil || !h.tab.surface.busy })
	if h.tab.surface != nil || h.eng.EditorFileOwned(h.path) || h.tab.modified() {
		t.Fatal("invalid source incorrectly acquired an editor")
	}
	if got, _ := os.ReadFile(h.path); string(got) != broken {
		t.Fatal("invalid source overwritten")
	}
}

func TestSpreadsheetArchiveDraftAndMultilineSource(t *testing.T) {
	h := newGridArchive(t, "draft.csv", []byte(gridExample))
	h.open(t, false)
	x, y := h.point(t, "D3")
	h.tt.ClickAt(x, y)
	h.tt.ClickAt(x, y)
	h.tt.Key(0, ui.KeyEnter)
	h.settle(t)
	if h.tab.modified() {
		t.Fatal("merely viewing a multiline cell changed raw content")
	}
	h.value(t, 0, 2, 3, "第一行\r\n第二行")
	h.openInSplit(h.path)
	h.settle(t)
	s := h.source(t, 0)
	if err := s.Paste(1, 2, "01234"); err != nil {
		t.Fatal(err)
	}
	h.settle(t)
	h.value(t, 1, 1, 2, "01234")
	if err := h.peerForGrid(t).Stop(); err != nil {
		t.Fatal(err)
	}
	h.inspectFileEditorBackup(h.tab)
	h.wait(t, func() bool { return !h.tab.surface.busy })
	rec := h.tab.surface.recovery
	if rec == nil || rec.Conflict || string(rec.Data) != strings.Replace(gridExample, "Coffee,10", "Coffee,01234", 1) {
		t.Fatal("missing confirmed grid backup")
	}
	h.restoreFileEditor(h.tab)
	h.settle(t)
	h.value(t, 0, 1, 2, "01234")
	h.value(t, 1, 1, 2, "01234")
	if !h.tab.modified() {
		t.Fatal("recovery marked file as saved")
	}
	h.tt.Key(ui.Cmd, ui.KeyS)
	h.settle(t)
	if data, err := os.ReadFile(h.path); err != nil || !bytes.Equal(data, rec.Data) {
		t.Fatalf("lost restored bytes: %v", err)
	}
}

func (h *gridArchive) peerForGrid(t *testing.T) *plugins.Instance {
	t.Helper()
	p, ok := h.plugins.mgr.Instance(h.tab.surface.plugin.PluginID)
	if !ok {
		t.Fatal("missing provider")
	}
	return p
}

func TestSpreadsheetArchiveScrollSettlesAfterTabSwitch(t *testing.T) {
	h := newGridArchive(t, "scroll.csv", []byte("item,qty\n"+strings.Repeat("Tea,1\n", 96)))
	h.open(t, false)
	g := h.source(t, 0)
	x, y := h.point(t, "B3")
	// Switch directly from a source tab and start scrolling immediately.
	// With no pointer hovering the tab strip or file tree, the selection
	// change must not keep requesting animation frames over the grid.
	for i := 0; i < 4; i++ {
		prev := g.visible.row
		h.tt.Scroll(x, y, 0, 117)
		if g.visible.row <= prev {
			t.Fatal("viewport did not move")
		}
		if h.tt.FramePending() {
			t.Fatalf("still repainting after scroll %d without further input", i+1)
		}
	}
}
