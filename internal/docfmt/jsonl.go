package docfmt

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"
)

// ParseJSONL parses newline-delimited JSON (.jsonl / .ndjson) into a tabular
// SpreadsheetSheet with columns ordered by first-seen JSON object keys.
func ParseJSONL(text string) (*SpreadsheetSheet, string) {
	sheet := &SpreadsheetSheet{Name: "JSONL"}
	if strings.TrimSpace(text) == "" {
		return sheet, ""
	}

	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	keyOrder := []string{}
	keyIdx := map[string]int{}
	type parsedRec struct {
		vals map[string]string
	}
	var records []parsedRec
	var warn string
	badLines := 0

	addKey := func(k string) {
		if _, ok := keyIdx[k]; !ok && len(keyOrder) < MaxXLSXColsPerSheet {
			keyIdx[k] = len(keyOrder)
			keyOrder = append(keyOrder, k)
		}
	}

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if len(records) >= MaxXLSXRowsPerSheet {
			sheet.Truncated = true
			break
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		var raw any
		if err := dec.Decode(&raw); err != nil {
			badLines++
			if warn == "" {
				warn = fmt.Sprintf("invalid JSON line: %v", err)
			}
			addKey("_raw")
			records = append(records, parsedRec{vals: map[string]string{"_raw": line}})
			continue
		}
		obj, ok := raw.(map[string]any)
		if !ok {
			addKey("value")
			records = append(records, parsedRec{vals: map[string]string{"value": formatJSONCell(raw)}})
			continue
		}
		// Extract keys in appearance order from the raw JSON line for stable, human-friendly columns.
		orderedKeys := extractOrderedJSONKeys(line)
		vals := make(map[string]string, len(obj))
		for _, k := range orderedKeys {
			if v, exists := obj[k]; exists {
				addKey(k)
				vals[k] = formatJSONCell(v)
			}
		}
		for k, v := range obj {
			if _, exists := vals[k]; !exists {
				addKey(k)
				vals[k] = formatJSONCell(v)
			}
		}
		records = append(records, parsedRec{vals: vals})
	}

	if len(keyOrder) == 0 || len(records) == 0 {
		return sheet, warn
	}

	sheet.Headers = keyOrder
	sheet.TotalCols = len(keyOrder)
	sheet.TotalRows = len(records)
	sheet.Rows = make([][]string, 0, len(records))
	for _, rec := range records {
		row := make([]string, len(keyOrder))
		for k, v := range rec.vals {
			if idx, ok := keyIdx[k]; ok {
				row[idx] = v
			}
		}
		sheet.Rows = append(sheet.Rows, row)
	}
	if badLines > 1 {
		warn = fmt.Sprintf("%d invalid JSON lines preserved as _raw", badLines)
	}
	return sheet, warn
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
