package docfmt

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// ErrPreviewTooLarge reports that a document exceeds the preview safety limits.
// Previews run on untrusted files, so every decompressed part is capped.
var ErrPreviewTooLarge = errors.New("file too large to preview")

const (
	// MaxPreviewPartBytes caps how many decompressed bytes are read from one
	// zip part holding document content (worksheet, shared strings, body).
	MaxPreviewPartBytes = 64 << 20
	// maxMetaPartBytes caps small metadata parts (workbook, relationships, styles).
	maxMetaPartBytes = 16 << 20
)

func tooLargeError(what string, limit int64) error {
	return fmt.Errorf("%s exceeds the %d MB preview limit: %w", what, limit>>20, ErrPreviewTooLarge)
}

// openZipPart opens f for streaming, refusing parts whose declared size is over
// limit and failing the read (rather than truncating silently) when the
// decompressed stream runs past it.
func openZipPart(f *zip.File, limit int64) (io.ReadCloser, error) {
	if f.UncompressedSize64 > uint64(limit) {
		return nil, tooLargeError(f.Name, limit)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	return &cappedPart{closer: rc, r: io.LimitReader(rc, limit+1), limit: limit, name: f.Name}, nil
}

// readZipPart reads a whole part of at most limit decompressed bytes.
func readZipPart(f *zip.File, limit int64) ([]byte, error) {
	rc, err := openZipPart(f, limit)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

type cappedPart struct {
	closer io.Closer
	r      io.Reader
	n      int64
	limit  int64
	name   string
	err    error
}

func (c *cappedPart) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.limit {
		c.err = tooLargeError(c.name, c.limit)
		return n - int(c.n-c.limit), c.err
	}
	return n, err
}

func (c *cappedPart) Close() error { return c.closer.Close() }

// truncateUTF8 cuts s to at most max bytes without splitting a rune. The result
// never shares memory with a longer s, so a huge source string can be freed.
func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	i := max
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return string([]byte(s[:i]))
}

// truncateCell caps one table cell at MaxXLSXCellBytes, marking the cut with an ellipsis.
func truncateCell(s string) string {
	if len(s) <= MaxXLSXCellBytes {
		return s
	}
	const ellipsis = "…"
	return truncateUTF8(s, MaxXLSXCellBytes-len(ellipsis)) + ellipsis
}
