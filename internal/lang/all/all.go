package all

import (
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/code"
	"github.com/ramayac/filelens/internal/lang/csv"
	"github.com/ramayac/filelens/internal/lang/dockerfile"
	"github.com/ramayac/filelens/internal/lang/env"
	"github.com/ramayac/filelens/internal/lang/golang"
	"github.com/ramayac/filelens/internal/lang/html"
	"github.com/ramayac/filelens/internal/lang/json"
	"github.com/ramayac/filelens/internal/lang/letlang"
	"github.com/ramayac/filelens/internal/lang/m3u"
	"github.com/ramayac/filelens/internal/lang/makefile"
	"github.com/ramayac/filelens/internal/lang/markdown"
	"github.com/ramayac/filelens/internal/lang/nfo"
	"github.com/ramayac/filelens/internal/lang/srt"
)

// DefaultRegistry returns a Registry with all built-in modular language packages registered.
func DefaultRegistry() *lang.Registry {
	langs := []lang.Language{
		golang.New(),
		json.New(),
		markdown.New(),
		html.New(),
		csv.New(),
		makefile.New(),
		dockerfile.New(),
		env.New(),
		m3u.New(),
		srt.New(),
		nfo.New(),
		letlang.New(),
	}
	langs = append(langs, code.All()...)
	return lang.NewRegistry(langs...)
}
