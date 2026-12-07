package code

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// All returns all built-in table-driven and structured languages provided by package code.
func All() []lang.Language {
	return []lang.Language{
		Shell(),
		YAML(),
		Python(),
		TypeScript(),
		JavaScript(),
		Java(),
		Processing(),
		CSS(),
		Nix(),
		RPMSpec(),
	}
}

func Shell() lang.Language {
	return New(Spec{
		LangName:        "Shell",
		Exts:            []string{".sh", ".bash", ".zsh", ".ksh", ".fish"},
		Names:           []string{".bashrc", ".zshrc", ".profile", ".bash_profile", ".zprofile"},
		Shebangs:        []string{"/sh", "/bash", "/zsh", "/fish", " sh", " bash", " zsh"},
		LineComment:     "#",
		BacktickStrings: true,
		DollarVars:      true,
		Keywords: wordSet(
			"if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done",
			"case", "esac", "in", "function", "select", "return", "exit", "break", "continue",
			"export", "local", "readonly", "unset", "shift", "trap", "set", "source", "eval", "exec",
		),
		Types: wordSet("echo", "printf", "read", "test", "true", "false", "cd", "pwd", "grep", "awk", "sed", "curl", "git"),
	})
}

func Python() lang.Language {
	return New(Spec{
		LangName:     "Python",
		Exts:         []string{".py", ".pyi", ".pyw"},
		Shebangs:     []string{"python"},
		LineComment:  "#",
		TripleQuotes: true,
		AtDirectives: true,
		Keywords: wordSet(
			"def", "class", "if", "elif", "else", "for", "while", "break", "continue", "pass",
			"return", "yield", "import", "from", "as", "try", "except", "finally", "raise",
			"with", "lambda", "and", "or", "not", "in", "is", "async", "await", "global", "nonlocal", "assert", "del", "match", "case",
		),
		Types: wordSet(
			"int", "float", "str", "bool", "bytes", "list", "dict", "set", "tuple", "object",
			"None", "True", "False", "self", "cls", "Exception", "Any", "Optional", "Union",
		),
	})
}

func TypeScript() lang.Language {
	return New(Spec{
		LangName:        "TypeScript",
		Exts:            []string{".ts", ".tsx", ".mts", ".cts"},
		LineComment:     "//",
		BlockComment:    true,
		BacktickStrings: true,
		AtDirectives:    true,
		Keywords: wordSet(
			"import", "export", "from", "default", "const", "let", "var", "function", "return",
			"if", "else", "switch", "case", "for", "while", "do", "break", "continue", "try", "catch", "finally", "throw",
			"class", "extends", "implements", "interface", "type", "enum", "namespace", "declare", "readonly",
			"public", "private", "protected", "static", "abstract", "new", "this", "super",
			"async", "await", "yield", "typeof", "keyof", "infer", "as", "in", "of", "instanceof", "void",
		),
		Types: wordSet(
			"string", "number", "boolean", "any", "unknown", "never", "null", "undefined", "true", "false",
			"Promise", "Array", "Record", "Partial", "Required", "Map", "Set", "Error", "Buffer", "console", "process",
		),
	})
}

func JavaScript() lang.Language {
	return New(Spec{
		LangName:        "JavaScript",
		Exts:            []string{".js", ".jsx", ".mjs", ".cjs"},
		Shebangs:        []string{"node"},
		LineComment:     "//",
		BlockComment:    true,
		BacktickStrings: true,
		Keywords: wordSet(
			"import", "export", "from", "default", "const", "let", "var", "function", "return",
			"if", "else", "switch", "case", "for", "while", "do", "break", "continue", "try", "catch", "finally", "throw",
			"class", "extends", "new", "this", "super", "async", "await", "yield", "typeof", "in", "of", "instanceof", "delete",
		),
		Types: wordSet(
			"null", "undefined", "true", "false", "Promise", "Array", "Object", "Map", "Set", "Error",
			"Buffer", "console", "process", "module", "require", "window", "document",
			// p5.js sketch builtins
			"setup", "draw", "preload", "createCanvas", "background", "fill", "noFill", "stroke", "noStroke",
			"rect", "ellipse", "circle", "line", "point", "translate", "rotate", "push", "pop", "width", "height", "mouseX", "mouseY",
		),
	})
}

func Java() lang.Language {
	return New(Spec{
		LangName:     "Java",
		Exts:         []string{".java"},
		LineComment:  "//",
		BlockComment: true,
		AtDirectives: true,
		Keywords: wordSet(
			"package", "import", "public", "private", "protected", "class", "interface", "enum", "record", "sealed", "permits",
			"extends", "implements", "static", "final", "abstract", "synchronized", "volatile", "transient", "native",
			"if", "else", "switch", "case", "default", "for", "while", "do", "break", "continue", "return",
			"try", "catch", "finally", "throw", "throws", "new", "this", "super", "instanceof", "assert",
		),
		Types: wordSet(
			"void", "boolean", "byte", "short", "int", "long", "float", "double", "char", "var",
			"true", "false", "null", "String", "Object", "Integer", "Long", "List", "Map", "Set", "Optional", "Stream", "System",
		),
	})
}

func Processing() lang.Language {
	return New(Spec{
		LangName:     "Processing",
		Exts:         []string{".pde"},
		LineComment:  "//",
		BlockComment: true,
		Keywords: wordSet(
			"public", "private", "class", "extends", "implements", "static", "final", "new", "this", "super",
			"if", "else", "switch", "case", "for", "while", "do", "break", "continue", "return", "import",
		),
		Types: wordSet(
			"void", "boolean", "int", "float", "double", "char", "byte", "color", "String", "PVector", "PImage", "PGraphics", "PShape", "PFont",
			"true", "false", "null", "setup", "draw", "size", "background", "fill", "noFill", "stroke", "noStroke",
			"rect", "ellipse", "line", "point", "translate", "rotate", "pushMatrix", "popMatrix", "width", "height", "mouseX", "mouseY", "frameCount",
		),
	})
}

func Nix() lang.Language {
	return New(Spec{
		LangName:     "Nix",
		Exts:         []string{".nix"},
		LineComment:  "#",
		BlockComment: true,
		NixMultiStr:  true,
		DollarVars:   true,
		Keywords: wordSet(
			"let", "in", "with", "rec", "inherit", "import", "if", "then", "else", "assert", "or",
		),
		Types: wordSet("true", "false", "null", "builtins", "pkgs", "lib", "config", "self", "inputs", "outputs"),
	})
}

func RPMSpec() lang.Language {
	return New(Spec{
		LangName:      "RPM Spec",
		Exts:          []string{".spec"},
		LineComment:   "#",
		DollarVars:    true,
		PercentMacros: true,
		Keywords:      wordSet("if", "then", "else", "fi", "for", "do", "done", "export", "install", "make", "cmake"),
		Types:         wordSet("true", "false", "noarch", "x86_64", "aarch64"),
	})
}

// YAML provides dedicated highlighting for .yml and .yaml files (keys, comments, strings, scalars, anchors).
func YAML() lang.Language { return yamlLang{} }

type yamlLang struct{}

func (yamlLang) Name() string { return "YAML" }
func (yamlLang) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".yml" || ext == ".yaml"
}
func (yamlLang) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return dst, state
	}
	if bytes.Equal(trimmed, []byte("---")) || bytes.Equal(trimmed, []byte("...")) {
		return append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkDirective}), state
	}
	i := 0
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < n && line[i] == '#' {
		return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), state
	}
	if i+1 < n && line[i] == '-' && (line[i+1] == ' ' || line[i+1] == '\t') {
		dst = append(dst, lang.Span{Start: i, End: i + 1, Kind: lang.TkOperator})
		i += 2
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	// Key: value
	if i < n && line[i] != '"' && line[i] != '\'' {
		for k := i; k < n; k++ {
			if line[k] == '#' && (k == i || line[k-1] == ' ') {
				break
			}
			if line[k] == ':' && (k+1 == n || line[k+1] == ' ' || line[k+1] == '\t') {
				dst = append(dst, lang.Span{Start: i, End: k, Kind: lang.TkKey})
				dst = append(dst, lang.Span{Start: k, End: k + 1, Kind: lang.TkOperator})
				i = k + 1
				break
			}
		}
	}
	// Remainder: strings, anchors, booleans, numbers, inline comments
	for i < n {
		c := line[i]
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), state
		}
		if c == '"' || c == '\'' {
			start := i
			i++
			for i < n {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == c {
					i++
					break
				}
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkString})
			continue
		}
		if (c == '&' || c == '*') && i+1 < n && isIdentStart(line[i+1]) {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkDirective})
			continue
		}
		if c >= '0' && c <= '9' && (i == 0 || line[i-1] == ' ' || line[i-1] == ':' || line[i-1] == '[' || line[i-1] == ',') {
			start := i
			for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '.' || line[i] == '-' || line[i] == 'x') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}
		if isIdentStart(c) {
			start := i
			for i < n && isIdentPart(line[i]) {
				i++
			}
			switch string(line[start:i]) {
			case "true", "false", "null", "yes", "no", "on", "off":
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKeyword})
			}
			continue
		}
		i++
	}
	return dst, state
}

// CSS provides highlighting for .css, .scss, and .less files.
func CSS() lang.Language { return cssLang{} }

type cssLang struct{}

func (cssLang) Name() string { return "CSS" }
func (cssLang) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".css" || ext == ".scss" || ext == ".less"
}
func (cssLang) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	i := 0
	if state == stBlockComment {
		if end := bytes.Index(line, []byte("*/")); end >= 0 {
			dst = append(dst, lang.Span{Start: 0, End: end + 2, Kind: lang.TkComment})
			i = end + 2
			state = stNone
		} else {
			return append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkComment}), stBlockComment
		}
	}
	for i < n {
		c := line[i]
		if c == '/' && i+1 < n && line[i+1] == '*' {
			if end := bytes.Index(line[i+2:], []byte("*/")); end >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 2 + end + 2, Kind: lang.TkComment})
				i += 2 + end + 2
				continue
			}
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), stBlockComment
		}
		if c == '/' && i+1 < n && line[i+1] == '/' {
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), state
		}
		if c == '@' && i+1 < n && isIdentStart(line[i+1]) {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkDirective})
			continue
		}
		if c == '"' || c == '\'' {
			start := i
			i++
			for i < n && line[i] != c {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkString})
			continue
		}
		if c == '#' && i+1 < n && isIdentPart(line[i+1]) {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}
		if c >= '0' && c <= '9' {
			start := i
			for i < n && (isIdentPart(line[i]) || line[i] == '.' || line[i] == '%') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}
		if isIdentStart(c) || c == '-' {
			start := i
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			if i < n && line[i] == ':' {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKey})
			} else if bytes.Equal(line[start:i], []byte("important")) && start > 0 && line[start-1] == '!' {
				dst = append(dst, lang.Span{Start: start - 1, End: i, Kind: lang.TkKeyword})
			}
			continue
		}
		i++
	}
	return dst, state
}
