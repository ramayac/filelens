package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

var colKinds = [6]lang.TokenKind{
	lang.TkCol0, lang.TkCol1, lang.TkCol2, lang.TkCol3, lang.TkCol4, lang.TkCol5,
}

// Language implements rainbow CSV/TSV highlighting and 't' aligned table view.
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

// ToggleKey returns 't' to toggle padded table alignment.
func (Language) ToggleKey() rune { return 't' }

// ToggleLabel returns the status bar label.
func (Language) ToggleLabel() string { return "table" }

// Transform aligns CSV columns with padding.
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
			if len(cell) > widths[j] {
				widths[j] = len(cell)
			}
		}
	}
	for j := range widths {
		if widths[j] > 48 {
			widths[j] = 48
		}
	}

	var out bytes.Buffer
	for _, row := range rows {
		for j, cell := range row {
			if j > 0 {
				out.WriteString(" | ")
			}
			out.WriteString(cell)
			if j < len(row)-1 && len(cell) < widths[j] {
				out.WriteString(strings.Repeat(" ", widths[j]-len(cell)))
			}
		}
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}
