package dockerfile

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

var instructions = map[string]struct{}{
	"FROM": {}, "RUN": {}, "CMD": {}, "LABEL": {}, "MAINTAINER": {},
	"EXPOSE": {}, "ENV": {}, "ADD": {}, "COPY": {}, "ENTRYPOINT": {},
	"VOLUME": {}, "USER": {}, "WORKDIR": {}, "ARG": {}, "ONBUILD": {},
	"STOPSIGNAL": {}, "HEALTHCHECK": {}, "SHELL": {},
}

// Language implements Dockerfile and .dockerignore syntax highlighting.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "Dockerfile" }

func (Language) Match(filename string, _ []byte) bool {
	base := strings.ToLower(filepath.Base(filename))
	return base == "dockerfile" ||
		strings.HasPrefix(base, "dockerfile.") ||
		strings.HasSuffix(base, ".dockerfile") ||
		base == ".dockerignore"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	if n == 0 {
		return dst, state
	}
	i := 0
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < n && line[i] == '#' {
		dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
		return dst, state
	}

	// Leading instruction keyword (when not a continuation line)
	if state == 0 && i < n {
		start := i
		for i < n && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		word := strings.ToUpper(string(line[start:i]))
		if _, ok := instructions[word]; ok {
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKeyword})
		} else {
			i = start
		}
	}

	// Scan remainder for --flags, AS stage, $VAR/${VAR}, strings, and # comments.
	for i < n {
		c := line[i]
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
			return dst, 0
		}
		if c == '"' || c == '\'' {
			q := c
			s := i
			i++
			for i < n {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == q {
					i++
					break
				}
				i++
			}
			dst = append(dst, lang.Span{Start: s, End: i, Kind: lang.TkString})
			continue
		}
		if c == '-' && i+1 < n && line[i+1] == '-' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			s := i
			for i < n && line[i] != ' ' && line[i] != '\t' {
				i++
			}
			dst = append(dst, lang.Span{Start: s, End: i, Kind: lang.TkAttr})
			continue
		}
		if c == '$' && i+1 < n {
			s := i
			i++
			if line[i] == '{' {
				if end := bytes.IndexByte(line[i:], '}'); end >= 0 {
					i += end + 1
				}
			} else {
				for i < n && (line[i] == '_' || (line[i] >= 'A' && line[i] <= 'Z') || (line[i] >= 'a' && line[i] <= 'z') || (line[i] >= '0' && line[i] <= '9')) {
					i++
				}
			}
			dst = append(dst, lang.Span{Start: s, End: i, Kind: lang.TkType})
			continue
		}
		// Highlight "AS" stage alias
		if (c == 'A' || c == 'a') && i+2 <= n && (line[i+1] == 'S' || line[i+1] == 's') &&
			(i == 0 || line[i-1] == ' ') && (i+2 == n || line[i+2] == ' ') {
			dst = append(dst, lang.Span{Start: i, End: i + 2, Kind: lang.TkDirective})
			i += 2
			continue
		}
		i++
	}

	// Track line continuation '\'
	trimmed := bytes.TrimRight(line, " \t")
	if len(trimmed) > 0 && trimmed[len(trimmed)-1] == '\\' {
		return dst, 1
	}
	return dst, 0
}
