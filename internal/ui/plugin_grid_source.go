package ui

import gp "gode/pkg/godeplugin"

// nativeGridSource is local to a view and a control. All methods run on the
// UI thread, never wait for a plugin and expose only validated page data.
type nativeGridSource interface {
	Size() (rows, cols int, ready bool)
	Column(col int) (gp.GridColumn, bool)
	Cell(row, col int) (rowID string, cell gp.GridCell, ok bool)
	Viewport(row, col, rows, cols int)
	Problem() error
	Retry()
	Copy(row, col, rows, cols int) error
	Paste(row, col int, text string) error
	Clear(row, col, rows, cols int) error
	Version() (revision, viewVersion uint64)
}
