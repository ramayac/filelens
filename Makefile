.PHONY: help build test test-unit test-e2e fuzz lint lint-wiki vuln bench pgo man install clean

BINARY      := filelens
SHORTCUT    := fl
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE        ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PREFIX      ?= /usr/local
MANDIR      ?= $(PREFIX)/share/man/man1

CGO_ENABLED ?= 0
export CGO_ENABLED

LDFLAGS     := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
GOFLAGS     := -trimpath -buildvcs=false

help: ## Show available Makefile targets
	@grep -E '^[a-zA-Z0-9_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

build: ## Build stripped static filelens binary (+ local fl symlink)
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/filelens
	ln -sf $(BINARY) $(SHORTCUT)

test: ## Run all unit, snapshot, and PTY E2E tests
	go test -v ./internal/... ./test/e2e/...

test-unit: ## Run unit and renderer snapshot tests only
	go test ./internal/...

test-e2e: ## Run real-binary PTY end-to-end tests
	go test -v ./test/e2e/...

fuzz: ## Run argument and parser fuzz targets
	go test -fuzz=FuzzParseArgs -fuzztime=10s ./internal/config
	go test -fuzz=FuzzParse -fuzztime=5s ./internal/pdf
	go test -fuzz=FuzzParse -fuzztime=5s ./internal/epub
	go test -fuzz=FuzzFromBytes -fuzztime=5s ./internal/archive
	go test -fuzz=FuzzParse -fuzztime=5s ./internal/torrent
	go test -fuzz=FuzzParsePicgrepJSON -fuzztime=5s ./internal/ocr

lint: ## Run go vet, gofmt, and wiki-engine lint verification
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "Run gofmt -s -w . on:" && gofmt -l . && exit 1)
	@$(MAKE) lint-wiki

lint-wiki: ## Validate wiki/ structure and links with wiki-engine
	wiki-engine lint

vuln: ## Run govulncheck vulnerability scan
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

sec: ## Run gosec static security analysis
	go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 -quiet -exclude-dir=internal/pdf/gopdf -exclude=G304 ./...

bench: ## Run allocation-tracked benchmarks
	go test -bench=. -benchmem ./internal/buffer ./internal/lang/all ./internal/pager ./internal/term

pgo: ## Capture default.pgo CPU profile from benchmarks
	go test -cpuprofile=cmd/filelens/default.pgo -bench=. ./internal/lang/all ./internal/pager ./internal/term

man: ## Compress man page for packaging
	gzip -kf man/filelens.1

install: build man ## Install filelens, fl symlink, and man page to $(PREFIX)
	install -d "$(DESTDIR)$(PREFIX)/bin" "$(DESTDIR)$(MANDIR)"
	install -m755 $(BINARY) "$(DESTDIR)$(PREFIX)/bin/$(BINARY)"
	ln -sf $(BINARY) "$(DESTDIR)$(PREFIX)/bin/$(SHORTCUT)"
	install -m644 man/filelens.1.gz "$(DESTDIR)$(MANDIR)/filelens.1.gz"

clean: ## Remove built binaries and temporary artifacts
	rm -f $(BINARY) $(SHORTCUT) man/filelens.1.gz
