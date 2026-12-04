package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

var colKinds = [6]lang.TokenKind{
	lang.TkCol0, lang.TkCol1, lang.TkCol2, lang.TkCol3, lang.TkCol4, lang.TkCol5,
}

const maxColWidth = 48

// Language implements rainbow CSV/TSV highlighting and 't' aligned Unicode table view.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "CSV" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".csv" || ext == ".tsv"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	if len(line) == 0 {
		return dst, state
	}
	// If already rendered as a Unicode box-drawing table, color borders and cells cleanly.
	if bytes.HasPrefix(line, []byte("┌")) || bytes.HasPrefix(line, []byte("├")) || bytes.HasPrefix(line, []byte("└")) {
		dst = append(dst, lang.Span{Start: 0, End: len(line), Kind: lang.TkOperator})
		return dst, state
	}
	if bytes.HasPrefix(line, []byte("│")) {
		return lexTableRow(line, dst), state
	}

	delim := byte(',')
	if bytes.IndexByte(line, '\t') >= 0 && bytes.IndexByte(line, ',') < 0 {
		delim = '\t'
	}

	col := 0
	start := 0
	inQuote := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == delim && !inQuote {
			if i > start {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: colKinds[col%len(colKinds)]})
			}
			dst = append(dst, lang.Span{Start: i, End: i + 1, Kind: lang.TkOperator})
			col++
			start = i + 1
		}
	}
	if start < len(line) {
		dst = append(dst, lang.Span{Start: start, End: len(line), Kind: colKinds[col%len(colKinds)]})
	}
	return dst, state
}

func lexTableRow(line []byte, dst []lang.Span) []lang.Span {
	bar := []byte("│")
	col := 0
	pos := 0
	for pos < len(line) {
		idx := bytes.Index(line[pos:], bar)
		if idx < 0 {
			if pos < len(line) {
				dst = append(dst, lang.Span{Start: pos, End: len(line), Kind: colKinds[col%len(colKinds)]})
			}
			break
		}
		if idx > 0 {
			dst = append(dst, lang.Span{Start: pos, End: pos + idx, Kind: colKinds[col%len(colKinds)]})
			col++
		}
		barStart := pos + idx
		barEnd := barStart + len(bar)
		dst = append(dst, lang.Span{Start: barStart, End: barEnd, Kind: lang.TkOperator})
		pos = barEnd
	}
	return dst
}

// ToggleKey returns 't' to toggle aligned Unicode table view.
func (Language) ToggleKey() rune { return 't' }

// ToggleLabel returns the status bar label.
func (Language) ToggleLabel() string { return "table" }

// Transform formats CSV/TSV as a Unicode box-drawing table using grapheme-safe display widths.
func (Language) Transform(src []byte) ([]byte, error) {
	r := stdcsv.NewReader(bytes.NewReader(src))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if bytes.IndexByte(src, '\t') >= 0 && bytes.IndexByte(src, ',') < 0 {
		r.Comma = '\t'
	}
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 {
		return src, err
	}

	var widths []int
	for _, row := range rows {
		for j, cell := range row {
			for len(widths) <= j {
				widths = append(widths, 0)
			}
			w := term.DisplayWidth(cell)
			if w > widths[j] {
				widths[j] = w
			}
		}
	}
	if len(widths) == 0 {
		return src, nil
	}
	for j := range widths {
		if widths[j] > maxColWidth {
			widths[j] = maxColWidth
		}
		if widths[j] < 1 {
			widths[j] = 1
		}
	}

	var out bytes.Buffer
	writeBorder(&out, widths, "┌", "┬", "┐")
	for i, row := range rows {
		out.WriteString("│")
		for j, colW := range widths {
			cell := ""
			if j < len(row) {
				cell = row[j]
			}
			out.WriteByte(' ')
			clipped, used := clipCell(cell, colW)
			out.WriteString(clipped)
			if used < colW {
				out.WriteString(strings.Repeat(" ", colW-used))
			}
			out.WriteString(" │")
		}
		out.WriteByte('\n')
		if i == 0 && len(rows) > 1 {
			writeBorder(&out, widths, "├", "┼", "┤")
		}
	}
	writeBorder(&out, widths, "└", "┴", "┘")
	return out.Bytes(), nil
}

func writeBorder(out *bytes.Buffer, widths []int, left, mid, right string) {
	out.WriteString(left)
	for j, w := range widths {
		if j > 0 {
			out.WriteString(mid)
		}
		out.WriteString(strings.Repeat("─", w+2))
	}
	out.WriteString(right)
	out.WriteByte('\n')
}

func clipCell(cell string, maxW int) (string, int) {
	if term.DisplayWidth(cell) <= maxW {
		return cell, term.DisplayWidth(cell)
	}
	if maxW <= 1 {
		return "…", 1
	}
	cut, used := term.SliceCols(cell, 0, maxW-1)
	return cut + "…", used + 1
}
