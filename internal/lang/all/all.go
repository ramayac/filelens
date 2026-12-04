package all

import (
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/csv"
	"github.com/ramayac/filelens/internal/lang/dockerfile"
	"github.com/ramayac/filelens/internal/lang/env"
	"github.com/ramayac/filelens/internal/lang/golang"
	"github.com/ramayac/filelens/internal/lang/html"
	"github.com/ramayac/filelens/internal/lang/json"
	"github.com/ramayac/filelens/internal/lang/makefile"
	"github.com/ramayac/filelens/internal/lang/markdown"
)

// DefaultRegistry returns a Registry with all built-in modular language packages registered.
func DefaultRegistry() *lang.Registry {
	return lang.NewRegistry(
		golang.New(),
		json.New(),
		markdown.New(),
		html.New(),
		csv.New(),
		makefile.New(),
		dockerfile.New(),
		env.New(),
	)
}
