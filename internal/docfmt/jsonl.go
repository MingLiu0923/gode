package docfmt

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MaxJSONLLineBytes caps one JSONL record. A longer line is not parsed: it is
// kept as a truncated _raw cell, the sheet is marked Truncated, and the lines
// after it are still read.
const MaxJSONLLineBytes = 4 << 20

// ParseJSONL parses newline-delimited JSON (.jsonl / .ndjson) into a tabular
// SpreadsheetSheet with columns ordered by first-seen JSON object keys. Rows are
// sparse, like ParseXLSX's, and cells are capped at MaxXLSXCellBytes.
func ParseJSONL(text string) (*SpreadsheetSheet, string) {
	sheet := &SpreadsheetSheet{Name: "JSONL"}
	if strings.TrimSpace(text) == "" {
		return sheet, ""
	}

	p := &jsonlParser{
		keyIdx:    map[string]int{},
		cellsLeft: MaxXLSXWorkbookCells,
		textLeft:  MaxXLSXWorkbookTextBytes,
	}
	for rest := text; rest != ""; {
		var line string
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			line, rest = rest, ""
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(p.rows) >= MaxXLSXRowsPerSheet {
			p.notes = append(p.notes, fmt.Sprintf("showing the first %d records", MaxXLSXRowsPerSheet))
			sheet.Truncated = true
			break
		}
		if !p.addRecord(p.parseLine(line)) {
			p.notes = append(p.notes, "preview limit reached")
			sheet.Truncated = true
			break
		}
	}

	if p.longLines > 0 {
		sheet.Truncated = true
	}
	warn := p.warning()
	if len(p.keyOrder) == 0 || len(p.rows) == 0 {
		return sheet, warn
	}
	sheet.Headers = p.keyOrder
	sheet.TotalCols = len(p.keyOrder)
	sheet.TotalRows = len(p.rows)
	sheet.Rows = p.rows
	return sheet, warn
}

type jsonlField struct {
	key string
	val string
}

type jsonlParser struct {
	keyOrder  []string
	keyIdx    map[string]int
	rows      [][]string
	cellsLeft int
	textLeft  int

	badLines  int
	firstErr  string
	longLines int
	notes     []string
}

// parseLine turns one non-empty line into its fields, in key order.
func (p *jsonlParser) parseLine(line string) []jsonlField {
	if len(line) > MaxJSONLLineBytes {
		p.longLines++
		return []jsonlField{{"_raw", truncateCell(line)}}
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		p.badLines++
		if p.firstErr == "" {
			p.firstErr = fmt.Sprintf("invalid JSON line: %v", err)
		}
		return []jsonlField{{"_raw", truncateCell(line)}}
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return []jsonlField{{"value", truncateCell(formatJSONCell(raw))}}
	}
	// Keys in appearance order from the raw JSON line give stable, human-friendly columns.
	fields := make([]jsonlField, 0, len(obj))
	seen := make(map[string]bool, len(obj))
	for _, k := range extractOrderedJSONKeys(line) {
		if v, exists := obj[k]; exists && !seen[k] {
			seen[k] = true
			fields = append(fields, jsonlField{k, truncateCell(formatJSONCell(v))})
		}
	}
	for k, v := range obj {
		if !seen[k] {
			fields = append(fields, jsonlField{k, truncateCell(formatJSONCell(v))})
		}
	}
	return fields
}

// addRecord stores fields as a sparse row, reporting false once the preview budget is spent.
func (p *jsonlParser) addRecord(fields []jsonlField) bool {
	cols := make([]int, len(fields))
	width := 0
	textBytes := 0
	for i, f := range fields {
		cols[i] = p.columnOf(f.key)
		if cols[i] < 0 || f.val == "" {
			continue
		}
		width = max(width, cols[i]+1)
		textBytes += len(f.val)
	}
	if width > p.cellsLeft || textBytes > p.textLeft {
		return false
	}
	row := make([]string, width)
	for i, f := range fields {
		if cols[i] >= 0 && cols[i] < width {
			row[cols[i]] = f.val
		}
	}
	p.cellsLeft -= width
	p.textLeft -= textBytes
	p.rows = append(p.rows, row)
	return true
}

func (p *jsonlParser) columnOf(k string) int {
	if idx, ok := p.keyIdx[k]; ok {
		return idx
	}
	if len(p.keyOrder) >= MaxXLSXColsPerSheet {
		return -1
	}
	idx := len(p.keyOrder)
	p.keyIdx[k] = idx
	p.keyOrder = append(p.keyOrder, k)
	return idx
}

func (p *jsonlParser) warning() string {
	var parts []string
	switch {
	case p.badLines > 1:
		parts = append(parts, fmt.Sprintf("%d invalid JSON lines preserved as _raw", p.badLines))
	case p.badLines == 1:
		parts = append(parts, p.firstErr)
	}
	if p.longLines > 0 {
		parts = append(parts, fmt.Sprintf("%d lines longer than %d MB shown truncated as _raw", p.longLines, MaxJSONLLineBytes>>20))
	}
	parts = append(parts, p.notes...)
	return strings.Join(parts, "; ")
}

func extractOrderedJSONKeys(line string) []string {
	dec := json.NewDecoder(strings.NewReader(line))
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil
	}
	var keys []string
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			break
		}
		if k, ok := kTok.(string); ok {
			keys = append(keys, k)
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			break
		}
	}
	return keys
}

func formatJSONCell(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case json.Number:
		return val.String()
	case bool:
		if val {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(b)
	}
}
