package env

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

var secretHints = []string{"SECRET", "TOKEN", "PASSWORD", "PASSWD", "API_KEY", "APIKEY", "PRIVATE_KEY", "CREDENTIAL", "AUTH", "KEY"}

// Language implements .env, .properties, .ini, and .conf highlighting + 'S' secret masking.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "Env/Properties" }

func (Language) Match(filename string, _ []byte) bool {
	base := strings.ToLower(filepath.Base(filename))
	ext := strings.ToLower(filepath.Ext(base))
	return base == ".env" ||
		strings.HasPrefix(base, ".env.") ||
		strings.HasSuffix(base, ".env") ||
		ext == ".properties" || ext == ".ini" || ext == ".conf" || ext == ".cfg"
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
	if i >= n {
		return dst, state
	}

	// Comments (# or ;)
	if line[i] == '#' || line[i] == ';' {
		dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
		return dst, state
	}

	// INI [section] header
	if line[i] == '[' {
		dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkHeading})
		return dst, state
	}

	// Optional `export ` prefix
	if bytes.HasPrefix(line[i:], []byte("export ")) {
		dst = append(dst, lang.Span{Start: i, End: i + 6, Kind: lang.TkKeyword})
		i += 7
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}

	// KEY = VALUE (or KEY: VALUE in .properties)
	sep := bytes.IndexAny(line[i:], "=:")
	if sep < 0 {
		return dst, state
	}
	sepPos := i + sep
	dst = append(dst, lang.Span{Start: i, End: sepPos, Kind: lang.TkKey})
	dst = append(dst, lang.Span{Start: sepPos, End: sepPos + 1, Kind: lang.TkOperator})

	valStart := sepPos + 1
	for valStart < n && (line[valStart] == ' ' || line[valStart] == '\t') {
		valStart++
	}
	if valStart < n {
		// Highlight ${VAR} interpolations inside value
		j := valStart
		for j < n {
			if line[j] == '$' && j+1 < n && line[j+1] == '{' {
				if j > valStart {
					dst = append(dst, lang.Span{Start: valStart, End: j, Kind: lang.TkString})
				}
				if end := bytes.IndexByte(line[j+2:], '}'); end >= 0 {
					dst = append(dst, lang.Span{Start: j, End: j + 2 + end + 1, Kind: lang.TkType})
					j += 2 + end + 1
					valStart = j
					continue
				}
			}
			j++
		}
		if valStart < n {
			dst = append(dst, lang.Span{Start: valStart, End: n, Kind: lang.TkString})
		}
	}
	return dst, state
}

// ToggleKey returns 'S' to mask sensitive secret values when screen-sharing.
func (Language) ToggleKey() rune { return 'S' }

// ToggleLabel returns the status bar label.
func (Language) ToggleLabel() string { return "masked" }

// Transform replaces values of secret-looking keys with "********".
func (Language) Transform(src []byte) ([]byte, error) {
	lines := bytes.Split(src, []byte("\n"))
	var out bytes.Buffer
	for idx, l := range lines {
		if idx > 0 {
			out.WriteByte('\n')
		}
		trimmed := bytes.TrimSpace(l)
		if len(trimmed) == 0 || trimmed[0] == '#' || trimmed[0] == ';' || trimmed[0] == '[' {
			out.Write(l)
			continue
		}
		eq := bytes.IndexByte(l, '=')
		if eq <= 0 {
			out.Write(l)
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(string(l[:eq]), "export ")))
		if isSecretKey(key) && len(bytes.TrimSpace(l[eq+1:])) > 0 {
			out.Write(l[:eq+1])
			out.WriteString("********")
		} else {
			out.Write(l)
		}
	}
	return out.Bytes(), nil
}

func isSecretKey(key string) bool {
	for _, h := range secretHints {
		if strings.Contains(key, h) {
			return true
		}
	}
	return false
}
