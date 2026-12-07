package lang

import (
	"path/filepath"
	"strings"
)

// TokenKind classifies a byte span in a source line.
type TokenKind uint8

const (
	TkPlain TokenKind = iota
	TkKeyword
	TkType
	TkString
	TkComment
	TkNumber
	TkOperator
	TkKey
	TkTag
	TkAttr
	TkHeading
	TkLink
	TkDirective
	TkCol0
	TkCol1
	TkCol2
	TkCol3
	TkCol4
	TkCol5
	TkMatch
)

// Span is a byte-offset token span within a single line.
type Span struct {
	Start int
	End   int
	Kind  TokenKind
}

// State is a bit-packed multiline lexer state carried across lines.
type State uint32

// Link represents a navigable reference found on a line.
type Link struct {
	Line     int    // 0-based line number
	Start    int    // byte offset in line
	End      int    // byte offset in line
	Label    string // display text
	Target   string // relative path, #anchor, Go import path, or https:// URL
	External bool   // true for http:// / https:// / mailto:
}

// Language is the core interface implemented by every language module.
type Language interface {
	Name() string
	Match(filename string, firstLine []byte) bool
	LexLine(line []byte, state State, dst []Span) ([]Span, State)
}

// LinkFinder is an optional capability interface for languages with navigable links/imports.
type LinkFinder interface {
	FindLinks(line []byte, lineNum int) []Link
}

// Transformer is an optional capability interface for on-the-fly view transforms
// (e.g. 'p' JSON pretty-print, 't' CSV align, 'S' .env secret masking).
type Transformer interface {
	ToggleKey() rune
	ToggleLabel() string
	Transform(src []byte) ([]byte, error)
}

// Theme maps TokenKind to 256-color ANSI SGR foreground/style sequences.
type Theme struct {
	Name      string
	Colors    [20]string
	LineNum   string
	StatusBar string
}

// GetTheme returns the built-in dark or light 256-color theme.
func GetTheme(name string) Theme {
	if strings.EqualFold(name, "light") {
		return Theme{
			Name:      "light",
			LineNum:   "\x1b[38;5;245m",
			StatusBar: "\x1b[38;5;232;48;5;252m",
			Colors: [20]string{
				TkPlain:     "",
				TkKeyword:   "\x1b[1;38;5;125m",
				TkType:      "\x1b[38;5;25m",
				TkString:    "\x1b[38;5;28m",
				TkComment:   "\x1b[38;5;244m",
				TkNumber:    "\x1b[38;5;91m",
				TkOperator:  "\x1b[38;5;239m",
				TkKey:       "\x1b[38;5;24m",
				TkTag:       "\x1b[1;38;5;124m",
				TkAttr:      "\x1b[38;5;130m",
				TkHeading:   "\x1b[1;38;5;25m",
				TkLink:      "\x1b[4;38;5;27m",
				TkDirective: "\x1b[1;38;5;130m",
				TkCol0:      "\x1b[38;5;24m",
				TkCol1:      "\x1b[38;5;28m",
				TkCol2:      "\x1b[38;5;130m",
				TkCol3:      "\x1b[38;5;91m",
				TkCol4:      "\x1b[38;5;125m",
				TkCol5:      "\x1b[38;5;23m",
				TkMatch:     "\x1b[7m",
			},
		}
	}
	return Theme{
		Name:      "dark",
		LineNum:   "\x1b[38;5;240m",
		StatusBar: "\x1b[38;5;255;48;5;236m",
		Colors: [20]string{
			TkPlain:     "",
			TkKeyword:   "\x1b[38;5;197m",
			TkType:      "\x1b[38;5;81m",
			TkString:    "\x1b[38;5;78m",
			TkComment:   "\x1b[38;5;242m",
			TkNumber:    "\x1b[38;5;141m",
			TkOperator:  "\x1b[38;5;248m",
			TkKey:       "\x1b[38;5;81m",
			TkTag:       "\x1b[38;5;197m",
			TkAttr:      "\x1b[38;5;214m",
			TkHeading:   "\x1b[1;38;5;81m",
			TkLink:      "\x1b[4;38;5;75m",
			TkDirective: "\x1b[1;38;5;214m",
			TkCol0:      "\x1b[38;5;81m",
			TkCol1:      "\x1b[38;5;78m",
			TkCol2:      "\x1b[38;5;214m",
			TkCol3:      "\x1b[38;5;141m",
			TkCol4:      "\x1b[38;5;197m",
			TkCol5:      "\x1b[38;5;117m",
			TkMatch:     "\x1b[7m",
		},
	}
}

// Registry holds registered language modules.
type Registry struct {
	langs []Language
}

// NewRegistry creates a Registry populated with the given languages.
func NewRegistry(langs ...Language) *Registry {
	return &Registry{langs: langs}
}

// Register appends a language module.
func (r *Registry) Register(l Language) {
	r.langs = append(r.langs, l)
}

// Detect returns the first matching Language for filename and firstLine, or Plain{}.
func (r *Registry) Detect(filename string, firstLine []byte) Language {
	base := filepath.Base(filename)
	for _, l := range r.langs {
		if l.Match(base, firstLine) {
			return l
		}
	}
	return Plain{}
}

// Plain is the zero-cost fallback language for plain text.
type Plain struct{}

func (Plain) Name() string                                  { return "Plain Text" }
func (Plain) Match(string, []byte) bool                     { return false }
func (Plain) LexLine([]byte, State, []Span) ([]Span, State) { return nil, 0 }

// CheckpointInterval is the line spacing between cached multiline states.
const CheckpointInterval = 512

// Cache stores lexer State checkpoints every CheckpointInterval lines so jumping to
// line 200,000 scans at most CheckpointInterval lines.
type Cache struct {
	lang   Language
	states map[int]State
}

// NewCache creates a checkpoint cache for l.
func NewCache(l Language) *Cache {
	return &Cache{
		lang:   l,
		states: map[int]State{0: 0},
	}
}

// Reset clears all checkpoints (call on reload or language switch).
func (c *Cache) Reset(l Language) {
	c.lang = l
	c.states = map[int]State{0: 0}
}

// StateAt returns the lexer State entering targetLine using the nearest checkpoint.
func (c *Cache) StateAt(targetLine int, getLine func(int) []byte) State {
	if targetLine <= 0 || c.lang == nil {
		return 0
	}
	if _, isPlain := c.lang.(Plain); isPlain {
		return 0
	}
	// Find highest cached checkpoint <= targetLine.
	startLine := (targetLine / CheckpointInterval) * CheckpointInterval
	for startLine > 0 {
		if _, ok := c.states[startLine]; ok {
			break
		}
		startLine -= CheckpointInterval
	}
	// Bound cold jumps on huge files (e.g. pressing G on a 10 GB log with 130M lines)
	// so rendering stays instant instead of lexing millions of intermediate lines.
	const maxColdLexLines = 50_000
	st := c.states[startLine]
	if targetLine-startLine > maxColdLexLines {
		startLine = max(targetLine-CheckpointInterval, 0)
		st = 0
	}
	var scratch []Span
	for i := startLine; i < targetLine; i++ {
		scratch, st = c.lang.LexLine(getLine(i), st, scratch[:0])
		if (i+1)%CheckpointInterval == 0 {
			c.states[i+1] = st
		}
	}
	return st
}
