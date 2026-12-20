package report

import (
	"archive/zip"
	"bufio"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Excel writes an .xlsx workbook straight to w: one sheet with a title, a subtitle, a bold header row (frozen,
// with filters) and the rows; dates as dates, amounts as numbers. Text is always text (never a formula or a
// link). Constant memory: only the first rows are held, to size the columns.
func Excel(w io.Writer, header []string, rows Rows, title, subtitle string) error {
	z := zip.NewWriter(w)
	sheetName := []rune(title)
	if len(sheetName) > 31 {
		sheetName = sheetName[:31]
	}
	widths := make([]float64, len(header))
	for i, h := range header {
		widths[i] = float64(min(max(utf8.RuneCountInString(h)+2, 10), 40))
	}
	// the first 300 rows size the columns (as before); then the rest stream straight out
	var held [][]any
	var b *bufio.Writer
	r, n := 5, 0
	put := func(row []any) error {
		if n >= MaxRows {
			textRow(b, r, []string{stopped(MaxRows)}, 0)
			r++
			return errStop
		}
		n++
		b.WriteString(`<row r="` + strconv.Itoa(r) + `">`)
		for c, v := range row {
			cellXML(b, c, r, v)
		}
		b.WriteString(`</row>`)
		r++
		return nil
	}
	begin := func() error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: "xl/worksheets/sheet1.xml", Method: zip.Deflate, Modified: time.Now()})
		if err != nil {
			return err
		}
		b = bufio.NewWriterSize(f, 64<<10)
		b.WriteString(xmlHead + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheetViews><sheetView workbookViewId="0">` +
			`<pane ySplit="4" topLeftCell="A5" activePane="bottomLeft" state="frozen"/><selection pane="bottomLeft"/></sheetView></sheetViews>` +
			`<sheetFormatPr defaultRowHeight="15"/><cols>`)
		for i, wd := range widths {
			c := strconv.Itoa(i + 1)
			b.WriteString(`<col min="` + c + `" max="` + c + `" width="` + strconv.FormatFloat(wd+0.71, 'f', 2, 64) + `" customWidth="1"/>`)
		}
		b.WriteString(`</cols><sheetData>`)
		textRow(b, 1, []string{title}, 2)
		textRow(b, 2, []string{subtitle}, 0)
		textRow(b, 4, header, 1)
		for _, row := range held {
			if err := put(row); err != nil {
				return err
			}
		}
		held = nil
		return nil
	}
	err := rows(func(row []any) error {
		if b == nil {
			if len(held) < 300 {
				held = append(held, append([]any(nil), row...))
				for c, v := range row {
					if s, ok := v.(string); ok && s != "" && c < len(widths) {
						widths[c] = float64(min(max(int(widths[c]), utf8.RuneCountInString(s)+2), 60))
					}
				}
				return nil
			}
			if err := begin(); err != nil {
				return err
			}
		}
		return put(row)
	})
	if err != nil && err != errStop {
		return err
	}
	if b == nil {
		if err := begin(); err != nil && err != errStop {
			return err
		}
	}
	last := max(4, r-1)
	ref := "A4:" + colName(max(len(header)-1, 0)) + strconv.Itoa(last)
	b.WriteString(`</sheetData><autoFilter ref="` + ref + `"/><pageMargins left="0.7" right="0.7" top="0.75" bottom="0.75" header="0.3" footer="0.3"/></worksheet>`)
	if err := b.Flush(); err != nil {
		return err
	}
	name := xmlText(string(sheetName))
	quoted := "'" + strings.ReplaceAll(string(sheetName), "'", "''") + "'"
	filter := xmlText(quoted) + "!$A$4:$" + colName(max(len(header)-1, 0)) + "$" + strconv.Itoa(last)
	files := []struct{ name, body string }{
		{"[Content_Types].xml", xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`},
		{"_rels/.rels", xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` + name +
			`" sheetId="1" r:id="rId1"/></sheets><definedNames><definedName name="_xlnm._FilterDatabase" localSheetId="0" hidden="1">` +
			filter + `</definedName></definedNames></workbook>`},
		{"xl/_rels/workbook.xml.rels", xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", styles},
	}
	for _, x := range files {
		f, err := z.CreateHeader(&zip.FileHeader{Name: x.name, Method: zip.Deflate, Modified: time.Now()})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(f, x.body); err != nil {
			return err
		}
	}
	return z.Close()
}

const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// styles: 0 plain, 1 the header row (bold, a line under), 2 the title, 3 a date and time, 4 money.
const styles = xmlHead + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd hh:mm"/></numFmts>` +
	`<fonts count="3"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font>` +
	`<font><b/><sz val="13"/><name val="Calibri"/></font></fonts>` +
	`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
	`<borders count="2"><border><left/><right/><top/><bottom/><diagonal/></border>` +
	`<border><left/><right/><top/><bottom style="thin"><color auto="1"/></bottom><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="5"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="0" borderId="1" xfId="0" applyFont="1" applyBorder="1"/>` +
	`<xf numFmtId="0" fontId="2" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`<xf numFmtId="4" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`

func colName(c int) string {
	s := ""
	for c++; c > 0; c = (c - 1) / 26 {
		s = string(rune('A'+(c-1)%26)) + s
	}
	return s
}

func textRow(b *bufio.Writer, r int, cells []string, style int) {
	b.WriteString(`<row r="` + strconv.Itoa(r) + `">`)
	for c, v := range cells {
		textCell(b, c, r, v, style)
	}
	b.WriteString(`</row>`)
}

func ref(c, r int) string { return colName(c) + strconv.Itoa(r) }

func textCell(b *bufio.Writer, c, r int, v string, style int) {
	b.WriteString(`<c r="` + ref(c, r) + `" t="inlineStr"`)
	if style != 0 {
		b.WriteString(` s="` + strconv.Itoa(style) + `"`)
	}
	b.WriteString(`><is><t xml:space="preserve">` + xmlText(v) + `</t></is></c>`)
}

func numCell(b *bufio.Writer, c, r int, v string, style int) {
	b.WriteString(`<c r="` + ref(c, r) + `"`)
	if style != 0 {
		b.WriteString(` s="` + strconv.Itoa(style) + `"`)
	}
	b.WriteString(`><v>` + v + `</v></c>`)
}

var excelEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

func cellXML(b *bufio.Writer, c, r int, v any) {
	switch x := v.(type) {
	case nil:
	case *string:
		if x != nil {
			cellXML(b, c, r, *x)
		}
	case *time.Time:
		if x != nil {
			cellXML(b, c, r, *x)
		}
	case string:
		if x != "" {
			textCell(b, c, r, x, 0)
		}
	case bool:
		if x {
			textCell(b, c, r, "Yes", 0)
		} else {
			textCell(b, c, r, "No", 0)
		}
	case time.Time:
		l := x.In(Nairobi)
		wall := time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
		d := wall.Sub(excelEpoch)
		secs := int64(d / time.Second)
		days := float64(secs/86400) + (float64(secs%86400)+float64(d%time.Second)/1e9)/86400
		numCell(b, c, r, strconv.FormatFloat(days, 'f', -1, 64), 3)
	case Money:
		numCell(b, c, r, money(int64(x)), 4)
	case Decimal:
		if _, err := strconv.ParseFloat(string(x), 64); err == nil {
			numCell(b, c, r, string(x), 4)
		}
	case int:
		numCell(b, c, r, strconv.Itoa(x), 0)
	case int64:
		numCell(b, c, r, strconv.FormatInt(x, 10), 0)
	case float64:
		numCell(b, c, r, strconv.FormatFloat(x, 'f', -1, 64), 0)
	default:
		textCell(b, c, r, Cell(v), 0)
	}
}

// xmlText escapes text and drops characters XML can't carry.
func xmlText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000:
			if r == utf8.RuneError {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
