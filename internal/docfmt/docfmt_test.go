package docfmt

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sample.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseXLSXMultiSheetInlineAndSharedStringsAndDates(t *testing.T) {
	xlsxPath := buildTestZip(t, map[string]string{
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Summary" sheetId="1" r:id="rId1"/>
    <sheet name="Details" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Target="/xl/worksheets/sheet2.xml"/>
</Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <si><t>Employee</t></si>
  <si><t>Alice</t></si>
  <si><r><t>Bob </t></r><r><t>Chen</t></r></si>
</sst>`,
		"xl/styles.xml": `<?xml version="1.0" encoding="UTF-8"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <cellXfs count="2">
    <xf numFmtId="0"/>
    <xf numFmtId="14"/>
  </cellXfs>
</styleSheet>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="s"><v>0</v></c>
      <c r="B1" t="inlineStr"><is><t>ShiftDate</t></is></c>
      <c r="C1" t="inlineStr"><is><t>Hours</t></is></c>
      <c r="D1" t="inlineStr"><is><t>Active</t></is></c>
    </row>
    <row r="2">
      <c r="A2" t="s"><v>1</v></c>
      <c r="B2" s="1"><v>46000</v></c>
      <c r="C2"><v>8.500000000000001</v></c>
      <c r="D2" t="b"><v>1</v></c>
    </row>
    <row r="3">
      <c r="A3" t="s"><v>2</v></c>
      <c r="C3"><v>6</v></c>
      <c r="D3" t="b"><v>0</v></c>
    </row>
  </sheetData>
</worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="inlineStr"><is><t>Key</t></is></c><c r="B1" t="inlineStr"><is><t>Value</t></is></c></row>
    <row r="2"><c r="A2" t="str"><v>Status</v></c><c r="B2" t="inlineStr"><is><t>OK</t></is></c></row>
  </sheetData>
</worksheet>`,
	})

	wb, err := ParseXLSX(xlsxPath)
	if err != nil {
		t.Fatalf("ParseXLSX: %v", err)
	}
	if len(wb.Sheets) != 2 {
		t.Fatalf("expected 2 sheets, got %d", len(wb.Sheets))
	}
	s1 := wb.Sheets[0]
	if s1.Name != "Summary" || len(s1.Headers) != 4 || s1.Headers[0] != "Employee" || s1.Headers[1] != "ShiftDate" {
		t.Fatalf("unexpected sheet1 headers: name=%q headers=%v", s1.Name, s1.Headers)
	}
	if len(s1.Rows) != 2 {
		t.Fatalf("expected 2 data rows in sheet1, got %d", len(s1.Rows))
	}
	if s1.Rows[0][0] != "Alice" || s1.Rows[0][1] != "2025-12-09" || s1.Rows[0][2] != "8.5" || s1.Rows[0][3] != "TRUE" {
		t.Fatalf("unexpected row 0: %v", s1.Rows[0])
	}
	// Sparse column C3 -> col index 2, empty B3 -> "".
	if s1.Rows[1][0] != "Bob Chen" || s1.Rows[1][1] != "" || s1.Rows[1][2] != "6" || s1.Rows[1][3] != "FALSE" {
		t.Fatalf("unexpected row 1: %v", s1.Rows[1])
	}
	csvOut := SheetToCSV(s1)
	if !strings.Contains(csvOut, "Employee,ShiftDate,Hours,Active") || !strings.Contains(csvOut, "Alice,2025-12-09,8.5,TRUE") {
		t.Fatalf("unexpected SheetToCSV:\n%s", csvOut)
	}

	s2 := wb.Sheets[1]
	if s2.Name != "Details" || len(s2.Rows) != 1 || s2.Rows[0][0] != "Status" || s2.Rows[0][1] != "OK" {
		t.Fatalf("unexpected sheet2: %+v", s2)
	}
}

func TestParseDOCXHeadingsRunsListsAndTables(t *testing.T) {
	docxPath := buildTestZip(t, map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p>
      <w:pPr><w:pStyle w:val="Heading1"/></w:pPr>
      <w:r><w:t>Release Spec</w:t></w:r>
    </w:p>
    <w:p>
      <w:r><w:t>Supports </w:t></w:r>
      <w:r><w:rPr><w:b/></w:rPr><w:t>bold</w:t></w:r>
      <w:r><w:t> and </w:t></w:r>
      <w:r><w:rPr><w:i/></w:rPr><w:t>italic</w:t></w:r>
    </w:p>
    <w:p>
      <w:pPr><w:numPr><w:ilvl w:val="0"/></w:numPr></w:pPr>
      <w:r><w:t>Bullet item</w:t></w:r>
    </w:p>
    <w:tbl>
      <w:tr><w:tc><w:p><w:r><w:t>Format</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Engine</w:t></w:r></w:p></w:tc></w:tr>
      <w:tr><w:tc><w:p><w:r><w:t>XLSX</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Pure Go</w:t></w:r></w:p></w:tc></w:tr>
    </w:tbl>
  </w:body>
</w:document>`,
	})

	doc, err := ParseDOCX(docxPath)
	if err != nil {
		t.Fatalf("ParseDOCX: %v", err)
	}
	if doc.Paragraphs != 3 || doc.Tables != 1 {
		t.Fatalf("expected 3 paragraphs + 1 table, got %+v", doc)
	}
	for _, want := range []string{"# Release Spec", "**bold**", "*italic*", "- Bullet item", "| Format | Engine |", "| XLSX | Pure Go |"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("expected %q in docx Markdown:\n%s", want, doc.Markdown)
		}
	}
}

func TestParseJSONL(t *testing.T) {
	raw := "{\"id\":1,\"name\":\"Alice\",\"meta\":{\"role\":\"admin\"}}\n{\"id\":2,\"name\":\"Bob\",\"active\":true}\nnot-json\n"
	sheet, warn := ParseJSONL(raw)
	if warn == "" {
		t.Fatalf("expected parse warning for invalid JSON line")
	}
	if len(sheet.Headers) != 5 || sheet.Headers[0] != "id" || sheet.Headers[1] != "name" {
		t.Fatalf("unexpected JSONL headers: %v", sheet.Headers)
	}
	if len(sheet.Rows) != 3 || sheet.Rows[0][2] != `{"role":"admin"}` || sheet.Rows[1][3] != "true" {
		t.Fatalf("unexpected JSONL rows: %+v", sheet.Rows)
	}
}

func TestMinimalPDFInspectAndRender(t *testing.T) {
	// Minimal valid 1-page PDF document.
	pdfBytes := []byte("%PDF-1.4\n" +
		"1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n" +
		"2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj\n" +
		"3 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] >> endobj\n" +
		"xref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \n" +
		"trailer << /Size 4 /Root 1 0 R >>\nstartxref\n183\n%%EOF\n")
	p := filepath.Join(t.TempDir(), "tiny.pdf")
	if err := os.WriteFile(p, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := InspectPDF(p)
	if err != nil {
		t.Fatalf("InspectPDF: %v", err)
	}
	if info.PageCount != 1 {
		t.Fatalf("expected 1 PDF page, got %+v", info)
	}
	if info.CanRender {
		img, err := RenderPDFPage(p, 1, 1.0)
		if err != nil {
			t.Fatalf("RenderPDFPage: %v", err)
		}
		if img == nil || img.Bounds().Dx() < 150 || img.Bounds().Dy() < 80 {
			t.Fatalf("unexpected rendered PDF image bounds: %v", img)
		}
	}
}
