package docfmt

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

type streamZipEntry struct {
	name string
	gen  func(w io.Writer)
}

// buildStreamingZip writes entries through generators so multi-megabyte parts
// never have to be held in memory by the test itself.
func buildStreamingZip(t *testing.T, name string, entries []streamZipEntry) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		e.gen(w)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func strGen(s string) func(w io.Writer) {
	return func(w io.Writer) { _, _ = io.WriteString(w, s) }
}

func repeatGen(prefix string, chunk []byte, times int, suffix string) func(w io.Writer) {
	return func(w io.Writer) {
		_, _ = io.WriteString(w, prefix)
		for i := 0; i < times; i++ {
			_, _ = w.Write(chunk)
		}
		_, _ = io.WriteString(w, suffix)
	}
}

func totalAllocMB() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.TotalAlloc) / (1 << 20)
}

func workbookXML(nSheets int) string {
	var b strings.Builder
	b.WriteString(`<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	for i := 0; i < nSheets; i++ {
		fmt.Fprintf(&b, `<sheet name="S%d" r:id="rId1"/>`, i)
	}
	b.WriteString(`</sheets></workbook>`)
	return b.String()
}

const workbookRels = `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`

func assertTooLarge(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected a 'too large to preview' error, got nil", what)
	}
	if !strings.Contains(err.Error(), "too large to preview") {
		t.Fatalf("%s: expected a 'too large to preview' error, got %v", what, err)
	}
}

func TestParseXLSXRejectsOversizedSharedStringsPart(t *testing.T) {
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	p := buildStreamingZip(t, "ss-bomb.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/sharedStrings.xml", repeatGen(`<sst><si><t>`, chunk, 80, `</t></si></sst>`)},
		{"xl/worksheets/sheet1.xml", strGen(`<worksheet><sheetData><row><c t="s"><v>0</v></c></row></sheetData></worksheet>`)},
	})
	before := totalAllocMB()
	wb, err := ParseXLSX(p)
	allocated := totalAllocMB() - before
	runtime.KeepAlive(wb)
	assertTooLarge(t, err, "80 MB sharedStrings part")
	if allocated > 64 {
		t.Fatalf("expected oversized part to be rejected cheaply, allocated %.0f MB", allocated)
	}
}

func TestParseXLSXRejectsTooManySharedStrings(t *testing.T) {
	p := buildStreamingZip(t, "ss-count.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/sharedStrings.xml", repeatGen(`<sst>`, []byte(`<si/>`), MaxXLSXSharedStrings+1, `</sst>`)},
		{"xl/worksheets/sheet1.xml", strGen(`<worksheet><sheetData><row><c t="s"><v>0</v></c></row></sheetData></worksheet>`)},
	})
	_, err := ParseXLSX(p)
	assertTooLarge(t, err, "shared string count")
}

func TestParseXLSXRejectsSharedStringsTextOverBudget(t *testing.T) {
	chunk := bytes.Repeat([]byte("B"), 1<<20)
	// Many medium strings whose sum exceeds the shared-strings text budget while
	// the part itself stays under the per-part limit.
	n := MaxXLSXSharedStringBytes/len(chunk) + 2
	p := buildStreamingZip(t, "ss-text.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/sharedStrings.xml", repeatGen(`<sst>`, append(append([]byte(`<si><t>`), chunk...), []byte(`</t></si>`)...), n, `</sst>`)},
		{"xl/worksheets/sheet1.xml", strGen(`<worksheet><sheetData><row><c t="s"><v>0</v></c></row></sheetData></worksheet>`)},
	})
	_, err := ParseXLSX(p)
	assertTooLarge(t, err, "shared strings text budget")
}

func TestParseXLSXOversizedWorksheetIsTruncatedVisibly(t *testing.T) {
	chunk := bytes.Repeat([]byte("7"), 1<<20)
	p := buildStreamingZip(t, "ws-bomb.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/worksheets/sheet1.xml", repeatGen(`<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>h</t></is></c></row><row><c r="A2"><v>`, chunk, 80, `</v></c></row></sheetData></worksheet>`)},
	})
	before := totalAllocMB()
	wb, err := ParseXLSX(p)
	allocated := totalAllocMB() - before
	if err != nil {
		t.Fatalf("an oversized worksheet should be truncated with a notice, got error %v", err)
	}
	sh := wb.Sheets[0]
	if !sh.Truncated || !strings.Contains(sh.Notice, "too large to preview") {
		t.Fatalf("expected truncation notice for oversized worksheet, truncated=%v notice=%q", sh.Truncated, sh.Notice)
	}
	if allocated > 400 {
		t.Fatalf("oversized worksheet allocated %.0f MB", allocated)
	}
}

func TestParseDOCXRejectsOversizedDocumentPart(t *testing.T) {
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	p := buildStreamingZip(t, "bomb.docx", []streamZipEntry{
		{"word/document.xml", repeatGen(`<document><body><p><r><t>`, chunk, 80, `</t></r></p></body></document>`)},
	})
	before := totalAllocMB()
	doc, err := ParseDOCX(p)
	allocated := totalAllocMB() - before
	runtime.KeepAlive(doc)
	assertTooLarge(t, err, "80 MB document.xml")
	if allocated > 64 {
		t.Fatalf("expected oversized document.xml to be rejected cheaply, allocated %.0f MB", allocated)
	}
}

func TestParseXLSXDedupesSheetsPointingAtSamePart(t *testing.T) {
	p := buildStreamingZip(t, "dup.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(4))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/worksheets/sheet1.xml", strGen(`<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>h</t></is></c></row><row><c r="A2"><v>1</v></c></row></sheetData></worksheet>`)},
	})
	wb, err := ParseXLSX(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(wb.Sheets) != 1 {
		t.Fatalf("expected 4 <sheet> entries targeting one part to yield 1 sheet, got %d", len(wb.Sheets))
	}
	if wb.Sheets[0].Name != "S0" {
		t.Fatalf("expected first sheet name to win, got %q", wb.Sheets[0].Name)
	}
}

func sheetSlots(wb *SpreadsheetWorkbook) (slots, textBytes int) {
	for _, sh := range wb.Sheets {
		for _, r := range sh.Rows {
			slots += len(r)
			for _, c := range r {
				textBytes += len(c)
			}
		}
	}
	return slots, textBytes
}

func TestParseXLSXCapsWorkbookCellSlots(t *testing.T) {
	p := buildStreamingZip(t, "amp.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/worksheets/sheet1.xml", func(w io.Writer) {
			_, _ = io.WriteString(w, `<worksheet><sheetData>`)
			for r := 1; r <= 50001; r++ {
				fmt.Fprintf(w, `<row><c r="IV%d"><v>1</v></c></row>`, r)
			}
			_, _ = io.WriteString(w, `</sheetData></worksheet>`)
		}},
	})
	wb, err := ParseXLSX(p)
	if err != nil {
		t.Fatal(err)
	}
	slots, _ := sheetSlots(wb)
	if slots > 3_000_000 {
		t.Fatalf("expected workbook cell slots to be capped at 3,000,000, got %d", slots)
	}
	sh := wb.Sheets[0]
	if !sh.Truncated || sh.Notice == "" {
		t.Fatalf("expected visible truncation notice, truncated=%v notice=%q", sh.Truncated, sh.Notice)
	}
}

func TestParseXLSXDoesNotPadRowsToMaxColumn(t *testing.T) {
	p := buildStreamingZip(t, "sparse.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/worksheets/sheet1.xml", strGen(`<worksheet><sheetData>
<row><c r="A1" t="inlineStr"><is><t>a</t></is></c><c r="B1" t="inlineStr"><is><t>b</t></is></c><c r="C1" t="inlineStr"><is><t>c</t></is></c></row>
<row><c r="A2"><v>1</v></c></row>
</sheetData></worksheet>`)},
	})
	wb, err := ParseXLSX(p)
	if err != nil {
		t.Fatal(err)
	}
	sh := wb.Sheets[0]
	if len(sh.Headers) != 3 || len(sh.Rows) != 1 {
		t.Fatalf("unexpected shape headers=%v rows=%v", sh.Headers, sh.Rows)
	}
	if len(sh.Rows[0]) != 1 {
		t.Fatalf("expected sparse row of 1 cell (padding is lazy), got %d cells", len(sh.Rows[0]))
	}
	if got, want := SheetToCSV(sh), "a,b,c\n1,,\n"; got != want {
		t.Fatalf("SheetToCSV must still pad rows to the header width: got %q want %q", got, want)
	}
}

func TestParseXLSXCapsCellTextAndWorkbookTextBudget(t *testing.T) {
	big := strings.Repeat("Z", 1<<20)
	nRows := MaxXLSXWorkbookTextBytes/MaxXLSXCellBytes + 200
	p := buildStreamingZip(t, "text-amp.xlsx", []streamZipEntry{
		{"xl/workbook.xml", strGen(workbookXML(1))},
		{"xl/_rels/workbook.xml.rels", strGen(workbookRels)},
		{"xl/sharedStrings.xml", strGen(`<sst><si><t>` + big + `</t></si></sst>`)},
		{"xl/worksheets/sheet1.xml", func(w io.Writer) {
			_, _ = io.WriteString(w, `<worksheet><sheetData>`)
			for r := 1; r <= nRows; r++ {
				fmt.Fprintf(w, `<row><c r="A%d" t="s"><v>0</v></c></row>`, r)
			}
			_, _ = io.WriteString(w, `</sheetData></worksheet>`)
		}},
	})
	wb, err := ParseXLSX(p)
	if err != nil {
		t.Fatal(err)
	}
	sh := wb.Sheets[0]
	for i, h := range sh.Headers {
		if len(h) > MaxXLSXCellBytes {
			t.Fatalf("header %d not capped: %d bytes", i, len(h))
		}
	}
	for i, r := range sh.Rows {
		for _, c := range r {
			if len(c) > MaxXLSXCellBytes {
				t.Fatalf("row %d cell not capped: %d bytes", i, len(c))
			}
		}
	}
	_, textBytes := sheetSlots(wb)
	if textBytes > MaxXLSXWorkbookTextBytes {
		t.Fatalf("expected workbook text capped at %d bytes, got %d", MaxXLSXWorkbookTextBytes, textBytes)
	}
	if !sh.Truncated || sh.Notice == "" {
		t.Fatalf("expected truncation notice once the text budget is exhausted")
	}
	if n := len(SheetToCSV(sh)); n > MaxXLSXWorkbookTextBytes+4*len(sh.Rows)+MaxXLSXCellBytes+64 {
		t.Fatalf("SheetToCSV output not bounded: %d bytes", n)
	}
}

func TestParseJSONLLongLineDoesNotDropFollowingLines(t *testing.T) {
	long := `{"a":"` + strings.Repeat("x", 5<<20) + `"}`

	sh, warn := ParseJSONL(long + "\n" + `{"a":"b"}` + "\n")
	if len(sh.Rows) != 2 {
		t.Fatalf("long first line: expected 2 rows, got %d (headers=%v warn=%q)", len(sh.Rows), sh.Headers, warn)
	}
	if !sh.Truncated || warn == "" {
		t.Fatalf("long first line: expected Truncated + warning, got truncated=%v warn=%q", sh.Truncated, warn)
	}

	sh, warn = ParseJSONL(`{"a":"1"}` + "\n" + long + "\n" + `{"a":"3"}` + "\n" + `{"a":"4"}` + "\n")
	if len(sh.Rows) != 4 {
		t.Fatalf("long middle line: expected 4 rows, got %d (warn=%q)", len(sh.Rows), warn)
	}
	if !sh.Truncated || warn == "" {
		t.Fatalf("long middle line: expected Truncated + warning")
	}
	last := sh.Rows[3]
	if len(last) == 0 || last[0] != "4" {
		t.Fatalf("expected rows after the long line to be preserved, last row=%v", last)
	}
	for i, r := range sh.Rows {
		for _, c := range r {
			if len(c) > MaxXLSXCellBytes {
				t.Fatalf("row %d cell not capped: %d bytes", i, len(c))
			}
		}
	}
}

func TestParseJSONLDoesNotPadSparseRows(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < 200; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"k%d":%d`, i, i)
	}
	b.WriteString("}\n")
	for i := 0; i < 1000; i++ {
		b.WriteString(`{"k0":1}` + "\n")
	}
	sh, _ := ParseJSONL(b.String())
	if len(sh.Headers) != 200 || len(sh.Rows) != 1001 {
		t.Fatalf("unexpected shape: headers=%d rows=%d", len(sh.Headers), len(sh.Rows))
	}
	if got := len(sh.Rows[1]); got != 1 {
		t.Fatalf("expected sparse JSONL row with 1 slot, got %d", got)
	}
}

func TestParseDOCXEscapesMarkdownInText(t *testing.T) {
	p := buildStreamingZip(t, "inj.docx", []streamZipEntry{
		{"word/document.xml", strGen(`<document><body>
<p><r><t>![logo](//attacker.example/share/x.png)</t></r></p>
<p><r><t>[Click to verify](file:///etc/passwd)</t></r></p>
<p><r><t>&lt;img src="x"&gt; # not heading</t></r></p>
<p><r><t>line one</t><br/><t># not a heading either</t></r></p>
<p><r><t>2024. not a list</t></r></p>
<p><r><t>- not a bullet</t></r></p>
<p><r><t>a | b</t></r></p>
<p><r><t>---</t></r></p>
<p><r><t>$$x$$ and ` + "`code`" + ` and *stars* and _under_ and ~~gone~~</t></r></p>
<p><r><rPr><b/></rPr><t>Bold [x](y)</t></r></p>
<tbl><tr><tc><p><r><t>![i](//h/s.png)</t></r></p></tc><tc><p><r><t>c|d</t></r></p></tc></tr></tbl>
</body></document>`)},
	})
	doc, err := ParseDOCX(p)
	if err != nil {
		t.Fatal(err)
	}
	html := parser.Parse(doc.Markdown).HTML()
	for _, bad := range []string{"<img", "<a ", "<h1", "<h2", "<ol", "<ul", "<hr", "<em>", "<del>", "<code>", "math"} {
		if strings.Contains(html, bad) {
			t.Fatalf("docx text produced markup %q:\nmarkdown:\n%s\nhtml:\n%s", bad, doc.Markdown, html)
		}
	}
	if !strings.Contains(html, "<strong>") {
		t.Fatalf("expected bold run formatting to survive escaping:\n%s", html)
	}
	if strings.Count(html, "<table>") != 1 {
		t.Fatalf("expected exactly the one real table, got html:\n%s", html)
	}
	for _, want := range []string{"![logo](//attacker.example/share/x.png)", "[Click to verify](file:///etc/passwd)", "2024. not a list", "a | b", "# not a heading either"} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected literal text %q to survive, html:\n%s", want, html)
		}
	}
}

func TestParseDOCXPlainTextIsUnescaped(t *testing.T) {
	p := buildStreamingZip(t, "plain.docx", []streamZipEntry{
		{"word/document.xml", strGen(`<document><body>
<p><pPr><pStyle val="Heading1"/></pPr><r><t>Title [1]</t></r></p>
<p><r><t>a *b* </t></r><r><rPr><b/></rPr><t>c_d</t></r></p>
<tbl><tr><tc><p><r><t>x|y</t></r></p></tc><tc><p><r><t>z</t></r></p></tc></tr></tbl>
</body></document>`)},
	})
	doc, err := ParseDOCX(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Title [1]\n\na *b* c_d\n\nx|y\tz"; doc.Text != want {
		t.Fatalf("plain text for copying:\n got %q\nwant %q", doc.Text, want)
	}
}

func TestParseDOCXNestedTableFlattensIntoCell(t *testing.T) {
	p := buildStreamingZip(t, "nest.docx", []streamZipEntry{
		{"word/document.xml", strGen(`<document><body><tbl>
<tr><tc><p><r><t>H1</t></r></p></tc><tc><p><r><t>H2</t></r></p></tc></tr>
<tr><tc><tbl><tr><tc><p><r><t>inner-a</t></r></p></tc><tc><p><r><t>inner-b</t></r></p></tc></tr><tr><tc><p><r><t>inner-c</t></r></p></tc></tr></tbl></tc><tc><p><r><t>OUTER-B</t></r></p></tc></tr>
<tr><tc><p><r><t>C1</t></r></p></tc><tc><p><r><t>C2</t></r></p></tc></tr>
</tbl></body></document>`)},
	})
	doc, err := ParseDOCX(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(doc.Markdown, "\n")
	if len(lines) != 4 {
		t.Fatalf("expected header + delimiter + 2 rows, got %d lines:\n%s", len(lines), doc.Markdown)
	}
	row := lines[2]
	for _, want := range []string{"inner-a", "inner-b", "inner-c", "OUTER-B"} {
		if !strings.Contains(row, want) {
			t.Fatalf("expected nested row to contain %q, got %q\n%s", want, row, doc.Markdown)
		}
	}
	if !strings.Contains(lines[3], "C1") || !strings.Contains(lines[3], "C2") {
		t.Fatalf("expected last outer row intact, got %q", lines[3])
	}
	if doc.Tables != 1 {
		t.Fatalf("expected 1 table, got %d", doc.Tables)
	}
}

func TestParseDOCXCapsMarkdownOutput(t *testing.T) {
	para := []byte(`<p><r><t>` + strings.Repeat("w ", 512) + `</t></r></p>`)
	n := MaxDOCXMarkdownBytes/1024 + 2048
	p := buildStreamingZip(t, "long.docx", []streamZipEntry{
		{"word/document.xml", repeatGen(`<document><body>`, para, n, `</body></document>`)},
	})
	doc, err := ParseDOCX(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Markdown) > MaxDOCXMarkdownBytes {
		t.Fatalf("expected Markdown capped at %d bytes, got %d", MaxDOCXMarkdownBytes, len(doc.Markdown))
	}
	if !doc.Truncated {
		t.Fatalf("expected Truncated flag when the Markdown cap is hit")
	}
}
