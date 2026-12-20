// Package report writes a dashboard table as a download: CSV (streamed, as Excel opens it), an Excel workbook
// (streamed: rows go out as they're read) or a printable PDF. Built on the standard library only: a few hundred
// lines instead of a spreadsheet and a PDF library in the binary.
//
// Values are nil, string, bool, time.Time, Money (cents), Decimal (text), int, int64 or float64.
package report

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// MaxRows: a download stops here (with a line saying so); a PDF stops at PDFMaxRows.
const (
	MaxRows    = 100_000
	PDFMaxRows = 2000
)

// Money is an amount in cents (shown with two places).
type Money int64

// Decimal is a number as the database gave it (shown with two places, kept exact in Excel).
type Decimal string

// Rows feeds the table to a writer one row at a time; it stops when yield returns an error.
type Rows func(yield func(row []any) error) error

// Nairobi: every date in a report is local time.
var Nairobi = time.FixedZone("EAT", 3*60*60)

var dangerous = "=+-@\t\r"

// Cell is a value as text (CSV and PDF): Yes/No, Nairobi dates, two places for money, and a quote in front of
// anything a spreadsheet would run as a formula.
func Cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "Yes"
		}
		return "No"
	case time.Time:
		return x.In(Nairobi).Format("2006-01-02 15:04")
	case *time.Time:
		if x == nil {
			return ""
		}
		return x.In(Nairobi).Format("2006-01-02 15:04")
	case Money:
		return money(int64(x))
	case Decimal:
		return twoPlaces(string(x))
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case *string:
		if x == nil {
			return ""
		}
		return Cell(*x)
	case string:
		if x != "" && strings.ContainsRune(dangerous, rune(x[0])) && !number(x) {
			return "'" + x // spreadsheet apps would run it as a formula
		}
		return x
	}
	return fmt.Sprint(v)
}

// twoPlaces rounds a decimal's text to two places, half to even, exactly (as Python's Decimal does).
func twoPlaces(v string) string {
	sign := ""
	if strings.HasPrefix(v, "-") || strings.HasPrefix(v, "+") {
		if v[0] == '-' {
			sign = "-"
		}
		v = v[1:]
	}
	whole, frac, _ := strings.Cut(v, ".")
	if whole == "" {
		whole = "0"
	}
	if strings.Trim(whole+frac, "0123456789") != "" {
		return sign + v
	}
	for len(frac) < 3 {
		frac += "0"
	}
	keep, rest := frac[:2], frac[2:]
	n, _ := strconv.ParseInt(whole+keep, 10, 64)
	half := rest[0] == '5' && strings.Trim(rest[1:], "0") == ""
	if rest[0] > '5' || (rest[0] == '5' && !half) || (half && n%2 == 1) {
		n++
	}
	return sign + money(n)
}

func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return sign + strconv.FormatInt(c/100, 10) + "." + fmt.Sprintf("%02d", c%100)
}

func number(s string) bool {
	t := strings.TrimSpace(s)
	_, err := strconv.ParseFloat(t, 64)
	return err == nil && !strings.ContainsAny(t, "xXpP") // no hex floats (Python's float() refuses them)
}

// stopped: the line a capped download ends with.
func stopped(n int) string {
	return "Stopped at " + thousands(n) + " rows. Narrow the filters to download the rest."
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// CSV streams the table: a UTF-8 byte-order mark (so Excel shows names and "KES" right), quoted only where
// needed, CRLF line ends: the bytes Python's csv module wrote.
func CSV(w io.Writer, header []string, rows Rows) error {
	b := bufio.NewWriterSize(w, 32<<10)
	b.WriteString("\ufeff")
	csvLine(b, header)
	n := 0
	err := rows(func(row []any) error {
		if n >= MaxRows {
			csvLine(b, []string{stopped(MaxRows)})
			return errStop
		}
		n++
		fields := make([]string, len(row))
		for i, v := range row {
			fields[i] = Cell(v)
		}
		csvLine(b, fields)
		return nil
	})
	if err != nil && err != errStop {
		_ = b.Flush()
		return err
	}
	return b.Flush()
}

type stop struct{}

func (stop) Error() string { return "stop" }

var errStop error = stop{}

// IsStop: the writer had enough rows (not a failure).
func IsStop(err error) bool { return err == errStop }

func csvLine(b *bufio.Writer, fields []string) {
	if len(fields) == 1 && fields[0] == "" {
		b.WriteString(`""` + "\r\n")
		return
	}
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		if strings.ContainsAny(f, ",\"\r\n") {
			b.WriteByte('"')
			b.WriteString(strings.ReplaceAll(f, `"`, `""`))
			b.WriteByte('"')
		} else {
			b.WriteString(f)
		}
	}
	b.WriteString("\r\n")
}
