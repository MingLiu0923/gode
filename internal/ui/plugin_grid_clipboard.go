package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	gp "gode/pkg/godeplugin"
)

func gridClipboardLimit() error {
	return errors.New(tr("一次最多处理 10,000 个单元格，内容和编辑请求分别不得超过 2 MiB。", "Select at most 10,000 cells. Clipboard text and edit payload must each fit in 2 MiB."))
}

// Spreadsheet clipboards use quoted TSV. Empty records and CRLF inside
// quoted values are significant, including the last empty column in a row.
func parseGridClipboard(text string) (rows, cols int, values []string, err error) {
	if len(text) > gp.MaxGridPageBytes {
		return 0, 0, nil, gridClipboardLimit()
	}
	invalid := errors.New(tr("请粘贴列数相同且引号完整的表格数据。", "Paste a rectangle with consistent column counts and balanced quotes."))
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return 0, 0, nil, invalid
	}
	width := 0
	for i := 0; ; {
		if len(values) >= gp.MaxGridEdits {
			return 0, 0, nil, gridClipboardLimit()
		}
		var value string
		if i < len(text) && text[i] == '"' {
			i++
			var b strings.Builder
			for {
				j := strings.IndexByte(text[i:], '"')
				if j < 0 {
					return 0, 0, nil, invalid
				}
				b.WriteString(text[i : i+j])
				i += j + 1
				if i == len(text) || text[i] != '"' {
					break
				}
				b.WriteByte('"')
				i++
			}
			if i < len(text) && text[i] != '\t' && text[i] != '\n' && text[i] != '\r' {
				return 0, 0, nil, invalid
			}
			value = b.String()
		} else {
			start := i
			for i < len(text) && text[i] != '\t' && text[i] != '\n' && text[i] != '\r' {
				i++
			}
			value = text[start:i]
		}
		values = append(values, value)
		width++
		if i < len(text) && text[i] == '\t' {
			i++
			continue
		}
		if rows == 0 {
			cols = width
		} else if width != cols {
			return 0, 0, nil, invalid
		}
		rows++
		width = 0
		if i < len(text) && text[i] == '\r' {
			i++
		}
		if i < len(text) && text[i] == '\n' {
			i++
		}
		if i == len(text) {
			return rows, cols, values, nil
		}
	}
}

func encodeGridClipboard(values []string, cols int) (string, error) {
	var b strings.Builder
	for i, v := range values {
		if i > 0 {
			if i%cols == 0 {
				b.WriteByte('\n')
			} else {
				b.WriteByte('\t')
			}
		}
		if strings.ContainsAny(v, "\t\r\n\"") || v == "" && cols == 1 {
			b.WriteByte('"')
			b.WriteString(strings.ReplaceAll(v, `"`, `""`))
			b.WriteByte('"')
		} else {
			b.WriteString(v)
		}
		if b.Len() > gp.MaxGridPageBytes {
			return "", gridClipboardLimit()
		}
	}
	return b.String(), nil
}

// Transfers get the same two-slot budget as viewport reads. Drain canceled
// page requests first, then fetch any missing parts in a single worker.
// The only effect is one complete clipboard write or one grid.edit event.
type gridTransfer struct {
	ctx            context.Context
	cancel         context.CancelFunc
	source         *gridSource
	area           gridRect
	write, running bool
	values         []string // nil + write means clear the selected rectangle
}

func (s *gridSource) Copy(row, col, rows, cols int) error {
	return s.transfer(gridRect{row, col, rows, cols}, false, nil)
}
func (s *gridSource) Clear(row, col, rows, cols int) error {
	return s.transfer(gridRect{row, col, rows, cols}, true, nil)
}
func (s *gridSource) Paste(row, col int, text string) error {
	rows, cols, values, err := parseGridClipboard(text)
	if err != nil {
		return err
	}
	return s.transfer(gridRect{row, col, rows, cols}, true, values)
}
func (s *gridSource) transfer(area gridRect, write bool, values []string) error {
	g := s.g
	if !g.active() || g.batch != nil || g.paused || !s.ready || s.disabled {
		return errors.New(tr("请等待表格加载完成。", "Wait for the grid to finish loading."))
	}
	if write && !s.writable {
		return errors.New(tr("表格只读。", "Read-only grid."))
	}
	if area.rows <= 0 || area.cols <= 0 || area.rows > gp.MaxGridEdits/area.cols {
		return gridClipboardLimit()
	}
	if area.row < 0 || area.col < 0 || area.row > s.rows-area.rows || area.col > s.cols-area.cols {
		return errors.New(tr("选区超出表格。请先添加足够的行和列。", "Selection extends beyond the grid. Add enough rows and columns first."))
	}
	if g.begin != nil {
		if err := g.begin(write); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(g.ctx, 30*time.Second)
	s.problem = nil
	g.batch = &gridTransfer{ctx: ctx, cancel: cancel, source: s, area: area, write: write, values: values}
	g.cancelReads(nil)
	g.pump()
	return nil
}

func (g *gridPager) startTransfer() {
	x := g.batch
	x.running = true
	s := x.source
	req, query, post := s.request(x.area), g.query, g.post
	// The worker may outlive the next scroll. Page contents are immutable.
	cache := slices.Clone(s.pages)
	rows, cols := s.rows, s.cols
	go func() {
		defer x.cancel()
		data, err := x.collect(req, query, cache, rows, cols)
		if err == nil && x.ctx.Err() != nil {
			data, err = nil, x.ctx.Err()
		}
		post(func() {
			if g.batch != x || !g.active() {
				return
			}
			g.batch = nil
			if g.sources[s.id] != s || g.version != req.ViewVersion || g.revision != req.Revision {
				data, err = nil, errors.New(tr("表格已改变，请重新选择。", "Grid changed. Select the range again."))
			}
			s.problem = err
			if g.finish != nil {
				g.finish(s.id, x.write, data, err)
			}
			g.pump()
		})
	}()
}

// Validate consistent IDs across pages, including cached cells the user saw.
// Position is discarded before sending the one atomic operation to the plugin.
func (x *gridTransfer) collect(req gp.RangeRequest, query gridQuery, pages []gridPage, rows, cols int) ([]byte, error) {
	a := x.area
	n := a.rows * a.cols
	var edits []gp.GridEdit
	var copied []string
	if x.write {
		edits = make([]gp.GridEdit, n)
	} else {
		copied = make([]string, n)
	}
	rowIDs, colIDs := make([]string, a.rows), make([]string, a.cols)
	rowAt, colAt := make(map[string]int), make(map[string]int)
	checkID := func(ids []string, positions map[string]int, i int, id string) bool {
		if ids[i] != "" {
			return ids[i] == id
		}
		if old, ok := positions[id]; ok && old != i {
			return false
		}
		ids[i], positions[id] = id, i
		return true
	}
	// Retain the original cache as a read-only identity baseline, including
	// cells outside this selection. A page must not reassign their IDs.
	baseline := gridSource{rows: rows, cols: cols, ready: true, pages: pages}
	budget := gp.MaxGridPageBytes
	filled := make([]bool, n)
	mappingErr := errors.New(tr("表格行列标识不一致，操作已取消。", "Inconsistent grid mapping. No changes were applied."))
	use := func(p gridPage) error {
		firstR, firstC := max(a.row, p.area.row), max(a.col, p.area.col)
		lastR, lastC := min(a.row+a.rows, p.area.row+len(p.data.Rows)), min(a.col+a.cols, p.area.col+len(p.data.Columns))
		for r := firstR; r < lastR; r++ {
			if err := x.ctx.Err(); err != nil {
				return err
			}
			for c := firstC; c < lastC; c++ {
				ri, cell, ok := p.cell(r, c)
				i, j := r-a.row, c-a.col
				if !ok || !checkID(rowIDs, rowAt, i, ri) || !checkID(colIDs, colAt, j, cell.ColumnID) {
					return mappingErr
				}
				if x.write && cell.ReadOnly {
					return fmt.Errorf(tr("第 %d 行第 %d 列只读，整次修改已取消。", "Cell at row %d, column %d is read-only. No changes were applied."), r+1, c+1)
				}
				index := i*a.cols + j
				if filled[index] {
					continue
				}
				filled[index] = true
				if x.write {
					edit := gp.GridEdit{RowID: ri, ColumnID: cell.ColumnID, Kind: "blank"}
					if x.values != nil {
						edit.Kind, edit.Value = "text", x.values[index]
					}
					budget -= len(ri) + len(cell.ColumnID) + len(edit.Value)
					edits[index] = edit
				} else {
					budget -= len(cell.Value)
					copied[index] = cell.Value
				}
				if budget < 0 {
					return gridClipboardLimit()
				}
			}
		}
		return nil
	}
	for _, p := range pages {
		if p.area.intersects(a) {
			if err := use(p); err != nil {
				return nil, err
			}
		}
	}
	for index, done := range filled {
		if done {
			continue
		}
		if err := x.ctx.Err(); err != nil {
			return nil, err
		}
		i, j := index/a.cols, index%a.cols
		q := req
		q.Row, q.Col = a.row+i, a.col+j
		q.Rows, q.Cols = min(a.rows-i, gp.MaxGridRows), min(a.cols-j, gp.MaxGridCols)
		page, err := readGridBlock(x.ctx, query, q)
		if err != nil {
			return nil, err
		}
		if err = baseline.checkPage(page.area, page.data); err != nil {
			return nil, err
		}
		// Consume and drop this wire page now. Wide selections must not
		// retain megabytes of source values, styles or tooltips per page.
		if err = use(page); err != nil {
			return nil, err
		}
		if !filled[index] {
			return nil, mappingErr
		}
	}
	if !x.write {
		text, err := encodeGridClipboard(copied, a.cols)
		if err != nil {
			return nil, err
		}
		return []byte(text), nil
	}
	data, err := json.Marshal(gp.GridEditPayload{Edits: edits})
	if err != nil {
		return nil, err
	}
	if len(data) > gp.MaxGridPageBytes {
		return nil, gridClipboardLimit()
	}
	return data, nil
}

func readGridBlock(ctx context.Context, q gridQuery, req gp.RangeRequest) (gridPage, error) {
	for {
		res, err := q(ctx, req)
		area := gridRect{req.Row, req.Col, req.Rows, req.Cols}
		if !gridTooLarge(err) || req.Rows == 1 && req.Cols == 1 {
			return gridPage{area: area, data: res}, err
		}
		a, _ := area.split()
		req.Rows, req.Cols = a.rows, a.cols
	}
}
