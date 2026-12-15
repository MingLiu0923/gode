package ui

import (
	"weak"

	"github.com/egoist/mygo/ui/editor"
)

// The active preview owns one snapshot. File names alone cannot distinguish
// reopening a file from editing the previous buffer.
type markdownDocument struct {
	buffer       weak.Pointer[editor.Buffer]
	version      uint64
	source       string
	headings     []mdHeading
	indexed      bool
	prose        *markdownProse
	diagrams     map[int]diagramFence
	diagramModes map[int]diagramMode
}

func (d *markdownDocument) text(buf *editor.Buffer) string {
	snap := buf.Snapshot()
	if d.buffer.Value() != buf || d.version != snap.Version() {
		*d = markdownDocument{buffer: weak.Make(buf), version: snap.Version(), source: snap.String()}
	}
	return d.source
}
