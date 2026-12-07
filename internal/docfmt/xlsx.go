package docfmt

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	MaxXLSXRowsPerSheet = 50000
	MaxXLSXColsPerSheet = 256
)

// SpreadsheetWorkbook holds parsed sheets from an .xlsx / .xlsm workbook.
type SpreadsheetWorkbook struct {
	Sheets    []*SpreadsheetSheet
	SizeBytes int64
}

// SpreadsheetSheet holds a single worksheet's normalized headers and rows.
type SpreadsheetSheet struct {
	Name       string
	Headers    []string
	Rows       [][]string
	TotalRows  int
	TotalCols  int
	Truncated  bool
	HeaderRow  int // 1-based source row used as header (0 if synthetic A/B/C headers)
}

// ParseXLSX reads an Excel .xlsx / .xlsm workbook from path using Go stdlib
// archive/zip + encoding/xml (zero external dependencies).
func ParseXLSX(filePath string) (*SpreadsheetWorkbook, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, fmt.Errorf("open xlsx archive: %w", err)
	}
	defer zr.Close()

	var totalSize int64
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		norm := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		files[norm] = f
		totalSize += int64(f.CompressedSize64)
	}

	sharedStrings := parseXLSXSharedStrings(files["xl/sharedStrings.xml"])
	dateStyles := parseXLSXDateStyles(files["xl/styles.xml"])
	sheetDefs, date1904, err := parseXLSXWorkbookMeta(files["xl/workbook.xml"], files["xl/_rels/workbook.xml.rels"])
	if err != nil {
		return nil, err
	}

	// Fallback if workbook.xml had no rels: scan xl/worksheets/sheet*.xml directly.
	if len(sheetDefs) == 0 {
		for name := range files {
			if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
				sheetDefs = append(sheetDefs, xlsxSheetDef{
					Name:   strings.TrimSuffix(path.Base(name), ".xml"),
					Target: name,
				})
			}
		}
	}

	wb := &SpreadsheetWorkbook{
		Sheets:    make([]*SpreadsheetSheet, 0, len(sheetDefs)),
		SizeBytes: totalSize,
	}
	for _, sd := range sheetDefs {
		zf := files[sd.Target]
		if zf == nil {
			// Case-insensitive lookup fallback for non-standard producers.
			for k, cand := range files {
				if strings.EqualFold(k, sd.Target) {
					zf = cand
					break
				}
			}
		}
		if zf == nil {
			continue
		}
		sheet, sErr := parseXLSXWorksheet(sd.Name, zf, sharedStrings, dateStyles, date1904)
		if sErr != nil {
			sheet = &SpreadsheetSheet{
				Name:    sd.Name,
				Headers: []string{"Error"},
				Rows:    [][]string{{sErr.Error()}},
			}
		}
		wb.Sheets = append(wb.Sheets, sheet)
	}
	if len(wb.Sheets) == 0 {
		return nil, fmt.Errorf("no readable worksheets found in workbook")
	}
	return wb, nil
}

// SheetToCSV encodes a parsed worksheet into standard RFC 4180 CSV text.
func SheetToCSV(s *SpreadsheetSheet) string {
	if s == nil {
		return ""
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if len(s.Headers) > 0 {
		_ = w.Write(s.Headers)
	}
	for _, r := range s.Rows {
		_ = w.Write(r)
	}
	w.Flush()
	return buf.String()
}

// ExcelColName converts a 0-based column index into an Excel column label (0->A, 25->Z, 26->AA).
func ExcelColName(idx int) string {
	if idx < 0 {
		return "?"
	}
	var out []byte
	n := idx + 1
	for n > 0 {
		n--
		out = append(out, byte('A'+(n%26)))
		n /= 26
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

type xlsxSheetDef struct {
	Name   string
	Target string
}

func parseXLSXWorkbookMeta(wbFile, relsFile *zip.File) ([]xlsxSheetDef, bool, error) {
	if wbFile == nil {
		return nil, false, nil
	}
	rels := map[string]string{}
	if relsFile != nil {
		if data, err := readZipBytes(relsFile); err == nil {
			var parsed struct {
				Relationships []struct {
					ID     string `xml:"Id,attr"`
					Target string `xml:"Target,attr"`
				} `xml:"Relationship"`
			}
			if xml.Unmarshal(data, &parsed) == nil {
				for _, r := range parsed.Relationships {
					rels[r.ID] = r.Target
				}
			}
		}
	}

	data, err := readZipBytes(wbFile)
	if err != nil {
		return nil, false, fmt.Errorf("read xl/workbook.xml: %w", err)
	}
	var wb struct {
		WorkbookPr struct {
			Date1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(data, &wb); err != nil {
		return nil, false, fmt.Errorf("parse xl/workbook.xml: %w", err)
	}

	// Handle namespaced r:id attribute via token scan if standard unmarshal left RID empty.
	needRIDs := false
	for _, s := range wb.Sheets {
		if s.RID == "" {
			needRIDs = true
			break
		}
	}
	if needRIDs {
		wb.Sheets = wb.Sheets[:0]
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			tok, tErr := dec.Token()
			if tErr != nil {
				break
			}
			se, ok := tok.(xml.StartElement)
			if !ok || se.Name.Local != "sheet" {
				continue
			}
			var name, rid string
			for _, attr := range se.Attr {
				switch attr.Name.Local {
				case "name":
					name = attr.Value
				case "id":
					rid = attr.Value
				}
			}
			if name != "" || rid != "" {
				wb.Sheets = append(wb.Sheets, struct {
					Name string `xml:"name,attr"`
					RID  string `xml:"id,attr"`
				}{Name: name, RID: rid})
			}
		}
	}

	date1904 := wb.WorkbookPr.Date1904 == "1" || strings.EqualFold(wb.WorkbookPr.Date1904, "true")
	defs := make([]xlsxSheetDef, 0, len(wb.Sheets))
	for i, s := range wb.Sheets {
		target := rels[s.RID]
		if target == "" {
			target = fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		}
		target = strings.ReplaceAll(target, "\\", "/")
		if strings.HasPrefix(target, "/") {
			target = strings.TrimPrefix(path.Clean(target), "/")
		} else if !strings.HasPrefix(target, "xl/") {
			target = path.Clean("xl/" + target)
		}
		name := s.Name
		if strings.TrimSpace(name) == "" {
			name = fmt.Sprintf("Sheet%d", i+1)
		}
		defs = append(defs, xlsxSheetDef{Name: name, Target: target})
	}
	return defs, date1904, nil
}

func parseXLSXSharedStrings(f *zip.File) []string {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var stringsOut []string
	var inSI bool
	var cur strings.Builder

	for {
		tok, tErr := dec.Token()
		if tErr != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				if inSI {
					var txt string
					if dec.DecodeElement(&txt, &el) == nil {
						cur.WriteString(txt)
					}
				}
			}
		case xml.EndElement:
			if el.Name.Local == "si" && inSI {
				stringsOut = append(stringsOut, cur.String())
				inSI = false
			}
		}
	}
	return stringsOut
}

// parseXLSXDateStyles returns a map of xf style index -> format kind ("date", "datetime", "time").
func parseXLSXDateStyles(f *zip.File) map[int]string {
	out := map[int]string{}
	if f == nil {
		return out
	}
	data, err := readZipBytes(f)
	if err != nil {
		return out
	}
	var styles struct {
		NumFmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		CellXfs []struct {
			NumFmtID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := xml.Unmarshal(data, &styles); err != nil {
		return out
	}
	customCodes := make(map[int]string, len(styles.NumFmts))
	for _, nf := range styles.NumFmts {
		customCodes[nf.ID] = nf.Code
	}
	for idx, xf := range styles.CellXfs {
		if kind := classifyExcelNumFmt(xf.NumFmtID, customCodes[xf.NumFmtID]); kind != "" {
			out[idx] = kind
		}
	}
	return out
}

func classifyExcelNumFmt(id int, code string) string {
	switch id {
	case 14, 15, 16, 17:
		return "date"
	case 18, 19, 20, 21, 45, 46, 47:
		return "time"
	case 22:
		return "datetime"
	}
	if code == "" {
		return ""
	}
	// Strip quoted literals and bracketed locale/color tokens like [Red] or [$USD].
	var cleaned strings.Builder
	inQuote := false
	inBracket := false
	for _, r := range code {
		switch {
		case r == '"':
			inQuote = !inQuote
		case inQuote:
		case r == '[':
			inBracket = true
		case r == ']':
			inBracket = false
		case !inBracket:
			cleaned.WriteRune(r)
		}
	}
	low := strings.ToLower(cleaned.String())
	hasDate := strings.ContainsAny(low, "yd")
	hasTime := strings.ContainsAny(low, "hs")
	switch {
	case hasDate && hasTime:
		return "datetime"
	case hasDate:
		return "date"
	case hasTime:
		return "time"
	default:
		return ""
	}
}

func formatExcelSerialDate(val string, kind string, date1904 bool) (string, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 2958465 {
		return "", false
	}
	days := int(math.Floor(f))
	frac := f - float64(days)
	sec := int(math.Round(frac * 86400))
	if sec >= 86400 {
		days++
		sec -= 86400
	}
	var base time.Time
	if date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else {
		// Excel 1900 date system includes the historical Lotus 1-2-3 leap-year bug (1900-02-29).
		if days >= 60 {
			days--
		}
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	t := base.AddDate(0, 0, days).Add(time.Duration(sec) * time.Second)
	switch kind {
	case "date":
		return t.Format("2006-01-02"), true
	case "time":
		return t.Format("15:04:05"), true
	case "datetime":
		if sec == 0 {
			return t.Format("2006-01-02"), true
		}
		return t.Format("2006-01-02 15:04:05"), true
	default:
		return "", false
	}
}

func parseXLSXWorksheet(name string, f *zip.File, shared []string, dateStyles map[int]string, date1904 bool) (*SpreadsheetSheet, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var rawRows [][]string
	maxCol := 0
	truncated := false
	totalRows := 0

	var inRow bool
	var curRow []string
	var nextCol int

	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return nil, tErr
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "row":
				totalRows++
				if len(rawRows) >= MaxXLSXRowsPerSheet {
					truncated = true
					_ = dec.Skip()
					continue
				}
				inRow = true
				curRow = nil
				nextCol = 0
			case "c":
				if !inRow {
					continue
				}
				var ref, cellType, styleStr string
				for _, attr := range el.Attr {
					switch attr.Name.Local {
					case "r":
						ref = attr.Value
					case "t":
						cellType = attr.Value
					case "s":
						styleStr = attr.Value
					}
				}
				colIdx := nextCol
				if parsedCol, ok := parseCellRefCol(ref); ok {
					colIdx = parsedCol
				}
				nextCol = colIdx + 1
				if colIdx < 0 || colIdx >= MaxXLSXColsPerSheet {
					_ = dec.Skip()
					continue
				}
				val := decodeXLSXCellValue(dec, cellType, styleStr, shared, dateStyles, date1904)
				if colIdx >= len(curRow) {
					grown := make([]string, colIdx+1)
					copy(grown, curRow)
					curRow = grown
				}
				curRow[colIdx] = val
				if colIdx+1 > maxCol {
					maxCol = colIdx + 1
				}
			}
		case xml.EndElement:
			if el.Name.Local == "row" && inRow {
				inRow = false
				// Trim trailing empty cells per row; skip completely empty leading rows later.
				lastNonEmpty := len(curRow) - 1
				for lastNonEmpty >= 0 && strings.TrimSpace(curRow[lastNonEmpty]) == "" {
					lastNonEmpty--
				}
				if lastNonEmpty >= 0 {
					rawRows = append(rawRows, curRow[:lastNonEmpty+1])
				} else if len(rawRows) > 0 {
					rawRows = append(rawRows, nil)
				}
			}
		}
	}

	// Trim trailing completely blank rows.
	for len(rawRows) > 0 && len(rawRows[len(rawRows)-1]) == 0 {
		rawRows = rawRows[:len(rawRows)-1]
	}

	sheet := &SpreadsheetSheet{
		Name:      name,
		TotalRows: totalRows,
		TotalCols: maxCol,
		Truncated: truncated,
	}
	if len(rawRows) == 0 || maxCol == 0 {
		return sheet, nil
	}

	// Use first non-empty row as column headers (like CSV / Excel tables), falling back to A/B/C.
	first := rawRows[0]
	headers := make([]string, maxCol)
	for i := 0; i < maxCol; i++ {
		var h string
		if i < len(first) {
			h = strings.TrimSpace(first[i])
		}
		if h == "" {
			h = ExcelColName(i)
		}
		headers[i] = h
	}
	sheet.Headers = headers
	sheet.HeaderRow = 1

	dataRows := make([][]string, 0, max(0, len(rawRows)-1))
	for _, rr := range rawRows[1:] {
		row := make([]string, maxCol)
		copy(row, rr)
		dataRows = append(dataRows, row)
	}
	sheet.Rows = dataRows
	return sheet, nil
}

func decodeXLSXCellValue(dec *xml.Decoder, cellType, styleStr string, shared []string, dateStyles map[int]string, date1904 bool) string {
	var rawVal string
	var inlineBuf strings.Builder
	var inIS bool
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "v":
				var v string
				if dec.DecodeElement(&v, &el) == nil {
					rawVal = v
				}
				continue
			case "is":
				inIS = true
				depth++
			case "t":
				if inIS {
					var v string
					if dec.DecodeElement(&v, &el) == nil {
						inlineBuf.WriteString(v)
					}
					continue
				}
				depth++
			default:
				depth++
			}
		case xml.EndElement:
			if el.Name.Local == "is" {
				inIS = false
			}
			depth--
		}
	}

	switch cellType {
	case "s":
		if idx, err := strconv.Atoi(strings.TrimSpace(rawVal)); err == nil && idx >= 0 && idx < len(shared) {
			return shared[idx]
		}
		return rawVal
	case "inlineStr":
		return inlineBuf.String()
	case "b":
		if strings.TrimSpace(rawVal) == "1" {
			return "TRUE"
		}
		return "FALSE"
	case "str", "e":
		return rawVal
	default:
		if rawVal == "" {
			return ""
		}
		if styleStr != "" {
			if sIdx, err := strconv.Atoi(styleStr); err == nil {
				if kind := dateStyles[sIdx]; kind != "" {
					if formatted, ok := formatExcelSerialDate(rawVal, kind, date1904); ok {
						return formatted
					}
				}
			}
		}
		return formatCleanExcelNumber(rawVal)
	}
}

// formatCleanExcelNumber removes IEEE-754 float noise from Excel numeric XML
// values (e.g. "12.340000000000001" -> "12.34") while preserving integer precision.
func formatCleanExcelNumber(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || (!strings.ContainsAny(s, ".eE")) {
		return s
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return s
	}
	// If value is close to a clean decimal with <=10 fractional digits, tidy float artifacts.
	if math.Abs(f) < 1e12 {
		rounded := math.Round(f*1e10) / 1e10
		if math.Abs(f-rounded) < 1e-12*math.Max(1, math.Abs(f)) {
			return strconv.FormatFloat(rounded, 'f', -1, 64)
		}
	}
	return s
}

func parseCellRefCol(ref string) (int, bool) {
	if ref == "" {
		return 0, false
	}
	col := 0
	seen := false
	for i := 0; i < len(ref); i++ {
		ch := ref[i]
		if ch >= 'A' && ch <= 'Z' {
			col = col*26 + int(ch-'A'+1)
			seen = true
		} else if ch >= 'a' && ch <= 'z' {
			col = col*26 + int(ch-'a'+1)
			seen = true
		} else {
			break
		}
	}
	if !seen {
		return 0, false
	}
	return col - 1, true
}

func readZipBytes(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
