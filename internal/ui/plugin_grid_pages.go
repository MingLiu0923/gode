package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"

	gp "gode/pkg/godeplugin"
)

// Only tiles intersecting the viewport are fetched. Keep recently visible
// tiles for short reversals, with one request budget shared by every grid
// node in this view. A document's other split has its own pager.
const (
	gridPageRows     = 64
	gridPageCols     = 16
	gridCacheLimit   = 12
	gridPendingLimit = 2
)

type gridQuery func(context.Context, gp.RangeRequest) (gp.RangeResult, error)
type gridRect struct{ row, col, rows, cols int }

func (a gridRect) intersects(b gridRect) bool {
	return a.row < b.row+b.rows && b.row < a.row+a.rows && a.col < b.col+b.cols && b.col < a.col+a.cols
}

// Split a rejected range, keeping both halves nonempty. The query budget
// remains unchanged. A single oversized cell is never silently truncated.
func (a gridRect) split() (gridRect, gridRect) {
	b := a
	if a.rows >= a.cols && a.rows > 1 {
		a.rows /= 2
		b.row += a.rows
		b.rows -= a.rows
	} else {
		a.cols /= 2
		b.col += a.cols
		b.cols -= a.cols
	}
	return a, b
}

func gridTooLarge(err error) bool {
	var rpc *gp.RPCError
	return errors.As(err, &rpc) && rpc.Code == gp.CodeLimit
}

type gridPage struct {
	area gridRect
	data gp.RangeResult
	used uint64
}

func (p *gridPage) cell(row, col int) (string, gp.GridCell, bool) {
	r, c := row-p.area.row, col-p.area.col
	if r < 0 || r >= len(p.data.Rows) || c < 0 || c >= len(p.data.Columns) {
		return "", gp.GridCell{}, false
	}
	record := &p.data.Rows[r]
	return record.ID, record.Cells[c], true
}

type gridSource struct {
	g          *gridPager
	id         string
	writable   bool
	disabled   bool
	rows, cols int
	ready      bool
	visible    gridRect
	wanted     []gridRect
	pages      []gridPage
	splits     map[gridRect]bool
	problem    error
}

func (s *gridSource) Size() (int, int, bool)    { return s.rows, s.cols, s.ready }
func (s *gridSource) Version() (uint64, uint64) { return s.g.revision, s.g.version }
func (s *gridSource) Problem() error            { return s.problem }
func (s *gridSource) Retry() {
	s.problem = nil
	s.plan()
	s.g.pump()
}

func (s *gridSource) Column(col int) (gp.GridColumn, bool) {
	for i := range s.pages {
		page := &s.pages[i]
		if c := col - page.area.col; c >= 0 && c < len(page.data.Columns) {
			return page.data.Columns[c], true
		}
	}
	return gp.GridColumn{}, false
}

func (s *gridSource) Cell(row, col int) (string, gp.GridCell, bool) {
	for i := range s.pages {
		if id, cell, ok := s.pages[i].cell(row, col); ok {
			return id, cell, true
		}
	}
	return "", gp.GridCell{}, false
}

type gridRead struct {
	source  *gridSource
	area    gridRect
	cancel  context.CancelFunc
	dropped bool
}

type gridPager struct {
	ctx               context.Context
	view              string
	revision, version uint64
	query             gridQuery
	post              func(func())
	live              func() bool
	authorized        func() bool
	begin             func(write bool) error
	finish            func(node string, write bool, data []byte, err error)

	sources                 map[string]*gridSource
	reads                   map[*gridRead]struct{}
	batch                   *gridTransfer
	paused, closed, hidden  bool
	tick                    uint64
	started, canceled, peak int
}

func (g *gridPager) source(id string) *gridSource {
	if g.sources == nil {
		g.sources = make(map[string]*gridSource)
	}
	if g.sources[id] == nil {
		g.sources[id] = &gridSource{g: g, id: id}
	}
	return g.sources[id]
}

func (g *gridPager) active() bool {
	return !g.closed && g.ctx.Err() == nil && (g.live == nil || g.live())
}

func (g *gridPager) close() {
	if g == nil || g.closed {
		return
	}
	g.closed = true
	g.cancelReads(nil)
	if g.batch != nil {
		g.batch.cancel()
	}
	g.sources = nil
}

func (g *gridPager) setVersion(revision, version uint64) {
	// Called on an explicit refresh, not on redraw. The provider may
	// have invalidated values even when the mapping stays the same.
	g.cancelReads(nil)
	if g.batch != nil {
		g.batch.cancel()
	}
	for _, s := range g.sources {
		s.pages, s.splits, s.wanted, s.problem = nil, nil, nil, nil
		s.visible = gridRect{}
		s.ready = false
	}
	g.revision, g.version = revision, version
}

func (g *gridPager) cancelReads(unwanted func(*gridRead) bool) {
	for r := range g.reads {
		if !r.dropped && (unwanted == nil || unwanted(r)) {
			r.dropped = true
			g.canceled++
			r.cancel()
		}
	}
}

func (s *gridSource) Viewport(row, col, rows, cols int) {
	if s.disabled || s.g.closed {
		return
	}
	v := gridRect{max(0, row), max(0, col), max(1, rows), max(1, cols)}
	if s.ready {
		v.row = min(v.row, max(0, s.rows-1))
		v.col = min(v.col, max(0, s.cols-1))
		v.rows = min(v.rows, max(1, s.rows-v.row))
		v.cols = min(v.cols, max(1, s.cols-v.col))
	}
	if v != s.visible {
		s.visible = v
		if len(s.splits) > 128 {
			for parent := range s.splits {
				if parent.intersects(v) {
					continue
				}
				if !slices.ContainsFunc(s.pages, func(page gridPage) bool { return page.area.intersects(parent) }) {
					delete(s.splits, parent)
				}
			}
		}
		s.plan()
		s.g.cancelReads(func(r *gridRead) bool { return r.source == s && !slices.Contains(s.wanted, r.area) })
	}
	s.g.pump()
}

// A split tree belongs to a single mapping. Failed oversized ranges that
// moved out of view do not consume more queries.
func (s *gridSource) plan() {
	v := s.visible
	s.wanted = s.wanted[:0]
	if v.rows <= 0 || v.cols <= 0 {
		return
	}
	var add func(gridRect)
	add = func(tile gridRect) {
		if len(s.wanted) > gridCacheLimit || !tile.intersects(v) {
			return
		}
		if s.splits[tile] {
			a, b := tile.split()
			add(a)
			add(b)
		} else {
			s.wanted = append(s.wanted, tile)
		}
	}
	for r := v.row / gridPageRows * gridPageRows; r < v.row+v.rows && len(s.wanted) <= gridCacheLimit; r += gridPageRows {
		for c := v.col / gridPageCols * gridPageCols; c < v.col+v.cols && len(s.wanted) <= gridCacheLimit; c += gridPageCols {
			add(gridRect{r, c, gridPageRows, gridPageCols})
		}
	}
	if len(s.wanted) > gridCacheLimit {
		s.problem = errors.New(tr("当前区域过大，请缩小窗口或减少单元格内容后重试。", "Visible data exceeds the page budget. Reduce the viewport or cell size and retry."))
		return
	}
	s.g.tick++
	for i := range s.pages {
		if s.pages[i].area.intersects(v) {
			s.pages[i].used = s.g.tick
		}
	}
}

func (s *gridSource) missing() (gridRect, bool) {
	if s.disabled || s.problem != nil {
		return gridRect{}, false
	}
next:
	for _, area := range s.wanted {
		for i := range s.pages {
			if s.pages[i].area == area {
				continue next
			}
		}
		for r := range s.g.reads {
			if r.source == s && r.area == area {
				continue next
			}
		}
		return area, true
	}
	return gridRect{}, false
}

func (g *gridPager) pump() {
	if !g.active() {
		return
	}
	if g.batch != nil {
		if len(g.reads) == 0 && !g.batch.running {
			g.startTransfer()
		}
		return
	}
	if g.paused || g.authorized != nil && !g.authorized() {
		return
	}
	for _, s := range g.sources {
		for len(g.reads) < gridPendingLimit {
			area, ok := s.missing()
			if !ok {
				break
			}
			g.start(s, area)
		}
	}
}

func (s *gridSource) request(area gridRect) gp.RangeRequest {
	return gp.RangeRequest{ViewID: s.g.view, Revision: s.g.revision, ViewVersion: s.g.version, NodeID: s.id,
		Row: area.row, Col: area.col, Rows: area.rows, Cols: area.cols}
}

func (g *gridPager) start(s *gridSource, area gridRect) {
	if g.reads == nil {
		g.reads = make(map[*gridRead]struct{})
	}
	ctx, cancel := context.WithCancel(g.ctx)
	r := &gridRead{source: s, area: area, cancel: cancel}
	g.reads[r] = struct{}{}
	g.started++
	g.peak = max(g.peak, len(g.reads))
	req, query, post := s.request(area), g.query, g.post
	go func() {
		defer cancel()
		page, err := query(ctx, req)
		post(func() {
			delete(g.reads, r)
			if !g.active() {
				return
			}
			if !r.dropped && (g.authorized == nil || g.authorized()) && g.sources[s.id] == s && req.Revision == g.revision && req.ViewVersion == g.version && slices.Contains(s.wanted, area) {
				s.accept(area, page, err)
			}
			g.pump()
		})
	}()
}

func (s *gridSource) accept(area gridRect, page gp.RangeResult, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		if gridTooLarge(err) {
			if area.rows == 1 && area.cols == 1 {
				s.problem = fmt.Errorf(tr("第 %d 行第 %d 列超过 2 MiB，无法编辑。", "Cell at row %d, column %d exceeds 2 MiB."), area.row+1, area.col+1)
				return
			}
			if s.splits == nil {
				s.splits = make(map[gridRect]bool)
			}
			s.splits[area] = true
			s.plan()
			return
		}
		s.problem = err
		return
	}
	if err = s.checkPage(area, page); err != nil {
		s.problem = err
		return
	}
	if !s.g.roomForPage() {
		s.problem = errors.New(tr("同时显示的数据页过多，缩小视口后重试。", "Too many visible pages. Reduce the viewport and retry."))
		return
	}
	s.rows, s.cols, s.ready = page.TotalRows, page.TotalCols, true
	s.g.tick++
	s.pages = append(s.pages, gridPage{area: area, data: page, used: s.g.tick})
}

// This is a per-view budget, including compound controls. Evicting a
// visible tile would make two grids request it from each other forever.
func (g *gridPager) roomForPage() bool {
	var victim *gridSource
	count, oldest := 0, 0
	for _, source := range g.sources {
		count += len(source.pages)
		for i, p := range source.pages {
			if p.area.intersects(source.visible) {
				continue
			}
			if victim == nil || p.used < victim.pages[oldest].used {
				victim, oldest = source, i
			}
		}
	}
	if count < gridCacheLimit {
		return true
	}
	if victim == nil {
		return false
	}
	victim.pages = slices.Delete(victim.pages, oldest, oldest+1)
	return true
}

// The wire validator covers a single page. Reconcile IDs across tiles too:
// a row displayed twice with different IDs cannot be safely edited.
func (s *gridSource) checkPage(area gridRect, p gp.RangeResult) error {
	if !s.ready {
		return nil
	}
	if s.rows != p.TotalRows || s.cols != p.TotalCols {
		return errors.New(tr("表格范围已变化，请刷新。", "Grid dimensions changed. Refresh the view."))
	}
	rows := make(map[string]int, len(p.Rows))
	for i, row := range p.Rows {
		rows[row.ID] = i + area.row
	}
	cols := make(map[string]int, len(p.Columns))
	for j, c := range p.Columns {
		cols[c.ID] = j + area.col
	}
	for _, cached := range s.pages {
		for i, row := range cached.data.Rows {
			pos := cached.area.row + i
			newPos, found := rows[row.ID]
			if found && newPos != pos || !found && pos >= area.row && pos < area.row+len(p.Rows) {
				return errors.New(tr("分页返回了不一致的行标识。", "Inconsistent row identity across pages."))
			}
		}
		for i, col := range cached.data.Columns {
			pos := cached.area.col + i
			newPos, found := cols[col.ID]
			if found && (newPos != pos || p.Columns[newPos-area.col].Title != col.Title) || !found && pos >= area.col && pos < area.col+len(p.Columns) {
				return errors.New(tr("分页返回了不一致的列标识。", "Inconsistent column identity across pages."))
			}
		}
		if area.intersects(cached.area) {
			for i, row := range p.Rows {
				for j, cell := range row.Cells {
					if _, old, ok := cached.cell(area.row+i, area.col+j); ok && old != cell {
						return errors.New(tr("同一版本的单元格内容或权限不一致。", "Conflicting cell values or permissions at the same revision."))
					}
				}
			}
		}
	}
	return nil
}
