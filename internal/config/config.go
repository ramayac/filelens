package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// LineRange represents a 1-based inclusive line range for --lines M-N pane mode.
type LineRange struct {
	Enabled bool
	Start   int // 1-based inclusive
	End     int // 1-based inclusive (0 means EOF)
}

// PluginToggle represents one explicit enable/disable override from FILELENS_PLUGINS or --plugins.
type PluginToggle struct {
	ID      string
	Enabled bool
}

// Config holds all 12-factor configuration resolved from environment variables and CLI flags.
type Config struct {
	Files              []string
	MetaOnly           bool
	JSONOutput         bool
	CatMode            bool
	Graph              bool
	GraphDepth         int
	GraphDepthSet      bool
	GraphPeek          int
	GraphPeekBytes     int
	GraphAll           bool
	GraphMaxNodes      int
	GraphMaxBytes      int
	Pane               LineRange
	LineNumbers        bool
	Wrap               bool
	RawANSI            bool
	Mouse              bool
	NoColor            bool
	MaskSecrets        bool
	MaskSecretsSet     bool
	CSVTable           bool
	CSVTableSet        bool
	OCR                bool
	PicgrepBin         string
	Browse             bool
	Upgrade            bool
	FromSource         bool
	RequireAttestation bool
	ListPlugins        bool
	PluginToggles      []PluginToggle
	Theme              string
	Icons              string // auto, nerd, unicode, none
	TabSize            int
	ShowVersion        bool
	ShowHelp           bool
	Debug              bool
}

// Default returns sensible defaults before env/flag overrides.
func Default() Config {
	return Config{
		LineNumbers:    true,
		Wrap:           false,
		CSVTable:       true,
		Theme:          "dark",
		Icons:          "auto",
		TabSize:        4,
		GraphDepth:     4,
		GraphPeekBytes: 2048,
		GraphMaxNodes:  10000,
		GraphMaxBytes:  16 * 1024 * 1024,
	}
}

// Parse resolves Config with precedence: defaults < env vars < CLI flags.
// It is pure (no global os.Args/os.Getenv mutation) for deterministic unit and fuzz testing.
func Parse(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := Default()

	// 1. Environment variables (12-factor)
	if v := getenv("NO_COLOR"); v != "" {
		cfg.NoColor = true
	}
	if getenv("TERM") == "dumb" {
		cfg.NoColor = true
	}
	if v := strings.TrimSpace(getenv("FILELENS_THEME")); v != "" {
		cfg.Theme = strings.ToLower(v)
	}
	if v := strings.TrimSpace(getenv("FILELENS_ICONS")); v != "" {
		cfg.Icons = strings.ToLower(v)
	}
	if v := strings.TrimSpace(getenv("FILELENS_TABSIZE")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 16 {
			cfg.TabSize = n
		}
	}
	if v := parseBoolEnv(getenv("FILELENS_MOUSE")); v != nil {
		cfg.Mouse = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_LINE_NUMBERS")); v != nil {
		cfg.LineNumbers = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_WRAP")); v != nil {
		cfg.Wrap = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_BROWSE")); v != nil {
		cfg.Browse = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_CSV_TABLE")); v != nil {
		cfg.CSVTable = *v
		cfg.CSVTableSet = true
	}
	if v := parseBoolEnv(getenv("FILELENS_MASK_SECRETS")); v != nil {
		cfg.MaskSecrets = *v
		cfg.MaskSecretsSet = true
	}
	if v := parseBoolEnv(getenv("FILELENS_RAW_ANSI")); v != nil {
		cfg.RawANSI = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_OCR")); v != nil {
		cfg.OCR = *v
	}
	if v := parseBoolEnv(getenv("FILELENS_GRAPH")); v != nil {
		cfg.Graph = *v
	}
	if v := strings.TrimSpace(getenv("FILELENS_GRAPH_DEPTH")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.GraphDepth = n
			cfg.GraphDepthSet = true
		}
	}
	if v := strings.TrimSpace(getenv("FILELENS_GRAPH_PEEK")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.GraphPeek = n
		}
	}
	if v := strings.TrimSpace(getenv("FILELENS_GRAPH_PEEK_BYTES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.GraphPeekBytes = n
		}
	}
	if v := strings.TrimSpace(getenv("FILELENS_GRAPH_MAX_NODES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.GraphMaxNodes = n
		}
	}
	if v := strings.TrimSpace(getenv("FILELENS_GRAPH_MAX_BYTES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.GraphMaxBytes = n
		}
	}
	if v := strings.TrimSpace(getenv("FILELENS_PICGREP")); v != "" {
		cfg.PicgrepBin = v
	}
	if v := strings.TrimSpace(getenv("FILELENS_PLUGINS")); v != "" {
		toggles, err := ParsePluginToggles(v)
		if err != nil {
			return cfg, err
		}
		cfg.PluginToggles = append(cfg.PluginToggles, toggles...)
	}

	// 2. CLI flags
	fs := flag.NewFlagSet("filelens", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var linesSpec string
	var pluginsSpec string
	var noLineNumbers bool

	fs.BoolVar(&cfg.MetaOnly, "m", cfg.MetaOnly, "metadata-only mode")
	fs.BoolVar(&cfg.MetaOnly, "meta", cfg.MetaOnly, "metadata-only mode")
	fs.BoolVar(&cfg.JSONOutput, "json", cfg.JSONOutput, "JSON output (with -m/--meta)")
	fs.BoolVar(&cfg.CatMode, "cat", cfg.CatMode, "cat mode (print and exit)")
	fs.BoolVar(&cfg.Graph, "graph", cfg.Graph, "emit directory graph as JSON and exit")
	fs.IntVar(&cfg.GraphDepth, "depth", cfg.GraphDepth, "with --graph, max directory depth (0 = unlimited)")
	fs.IntVar(&cfg.GraphPeek, "peek", cfg.GraphPeek, "with --graph, leading UTF-8 lines per text file")
	fs.IntVar(&cfg.GraphPeekBytes, "peek-bytes", cfg.GraphPeekBytes, "with --graph, max peek bytes per file")
	fs.BoolVar(&cfg.GraphAll, "a", cfg.GraphAll, "with --graph, include hidden dotfiles and dot-directories")
	fs.BoolVar(&cfg.GraphAll, "all", cfg.GraphAll, "with --graph, include hidden dotfiles and dot-directories")
	fs.IntVar(&cfg.GraphMaxNodes, "max-nodes", cfg.GraphMaxNodes, "with --graph, max nodes before truncating")
	fs.IntVar(&cfg.GraphMaxBytes, "max-bytes", cfg.GraphMaxBytes, "with --graph, max total embedded peek bytes")
	fs.StringVar(&linesSpec, "lines", "", "pane mode line range M-N (1-based inclusive)")
	fs.BoolVar(&cfg.LineNumbers, "n", cfg.LineNumbers, "show line numbers")
	fs.BoolVar(&cfg.LineNumbers, "line-numbers", cfg.LineNumbers, "show line numbers")
	fs.BoolVar(&noLineNumbers, "N", false, "hide line numbers")
	fs.BoolVar(&cfg.Wrap, "w", cfg.Wrap, "word-wrap long lines")
	fs.BoolVar(&cfg.Wrap, "wrap", cfg.Wrap, "word-wrap long lines")
	fs.BoolVar(&cfg.RawANSI, "R", cfg.RawANSI, "pass through raw ANSI SGR color sequences")
	fs.BoolVar(&cfg.RawANSI, "raw-ansi", cfg.RawANSI, "pass through raw ANSI SGR color sequences")
	fs.BoolVar(&cfg.Mouse, "mouse", cfg.Mouse, "enable SGR mouse click/scroll")
	fs.BoolVar(&cfg.NoColor, "no-color", cfg.NoColor, "disable ANSI colors")
	fs.BoolVar(&cfg.MaskSecrets, "mask-secrets", cfg.MaskSecrets, "mask secret values in .env/properties files")
	fs.BoolVar(&cfg.CSVTable, "csv-table", cfg.CSVTable, "open CSV/TSV files as aligned Unicode tables (default true)")
	fs.BoolVar(&cfg.OCR, "ocr", cfg.OCR, "run picgrep OCR on images/scanned PDFs in --cat and -m/--meta modes")
	fs.StringVar(&pluginsSpec, "plugins", "", "comma-separated plugin overrides (e.g. epub,-csv_table)")
	fs.BoolVar(&cfg.ListPlugins, "list-plugins", false, "list registered plugins and their status, then exit")
	fs.BoolVar(&cfg.Browse, "b", cfg.Browse, "browse mode: Left/Right step sibling files, Home/u opens parent dir")
	fs.BoolVar(&cfg.Browse, "browse", cfg.Browse, "browse mode: Left/Right step sibling files, Home/u opens parent dir")
	fs.BoolVar(&cfg.Upgrade, "upgrade", false, "self-upgrade to the latest verified GitHub release")
	fs.BoolVar(&cfg.FromSource, "from-source", false, "with --upgrade, install from source via pinned go install")
	fs.BoolVar(&cfg.RequireAttestation, "require-attestation", false, "with --upgrade, fail if build provenance attestation is unavailable")
	fs.StringVar(&cfg.Theme, "theme", cfg.Theme, "color theme (dark, light)")
	fs.StringVar(&cfg.Icons, "icons", cfg.Icons, "icon set: auto, nerd, unicode, none")
	fs.IntVar(&cfg.TabSize, "tabsize", cfg.TabSize, "tab stop width (1-16)")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and exit")
	fs.BoolVar(&cfg.ShowVersion, "V", false, "print version and exit")
	fs.BoolVar(&cfg.Debug, "debug", false, "write diagnostic logs to stderr")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			cfg.ShowHelp = true
			return cfg, nil
		}
		return cfg, err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "csv-table":
			cfg.CSVTableSet = true
		case "mask-secrets":
			cfg.MaskSecretsSet = true
		case "depth":
			cfg.GraphDepthSet = true
		}
	})
	if strings.TrimSpace(pluginsSpec) != "" {
		toggles, err := ParsePluginToggles(pluginsSpec)
		if err != nil {
			return cfg, err
		}
		cfg.PluginToggles = append(cfg.PluginToggles, toggles...)
	}

	if noLineNumbers {
		cfg.LineNumbers = false
	}
	if cfg.TabSize < 1 || cfg.TabSize > 16 {
		return cfg, fmt.Errorf("invalid --tabsize %d: must be between 1 and 16", cfg.TabSize)
	}
	if cfg.GraphDepth < 0 {
		return cfg, fmt.Errorf("invalid --depth %d: must be >= 0", cfg.GraphDepth)
	}
	if cfg.GraphPeek < 0 {
		return cfg, fmt.Errorf("invalid --peek %d: must be >= 0", cfg.GraphPeek)
	}
	if cfg.GraphPeekBytes < 1 {
		return cfg, fmt.Errorf("invalid --peek-bytes %d: must be >= 1", cfg.GraphPeekBytes)
	}
	if cfg.GraphMaxNodes < 1 {
		return cfg, fmt.Errorf("invalid --max-nodes %d: must be >= 1", cfg.GraphMaxNodes)
	}
	if cfg.GraphMaxBytes < 1 {
		return cfg, fmt.Errorf("invalid --max-bytes %d: must be >= 1", cfg.GraphMaxBytes)
	}
	cfg.Theme = strings.ToLower(strings.TrimSpace(cfg.Theme))
	switch cfg.Theme {
	case "", "dark", "light":
		if cfg.Theme == "" {
			cfg.Theme = "dark"
		}
	default:
		return cfg, fmt.Errorf("unknown --theme %q (supported: dark, light)", cfg.Theme)
	}
	cfg.Icons = strings.ToLower(strings.TrimSpace(cfg.Icons))
	switch cfg.Icons {
	case "", "auto", "nerd", "unicode", "none":
		if cfg.Icons == "" {
			cfg.Icons = "auto"
		}
	default:
		return cfg, fmt.Errorf("unknown --icons %q (supported: auto, nerd, unicode, none)", cfg.Icons)
	}

	if linesSpec != "" {
		lr, err := ParseLineRange(linesSpec)
		if err != nil {
			return cfg, err
		}
		cfg.Pane = lr
	}

	if cfg.JSONOutput && !cfg.MetaOnly && !cfg.Upgrade && !cfg.ListPlugins && !cfg.Graph {
		cfg.MetaOnly = true
	}

	cfg.Files = fs.Args()
	return cfg, nil
}

// ParseLineRange parses "M-N", "M-", or "M" (1-based inclusive).
func ParseLineRange(spec string) (LineRange, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return LineRange{}, errors.New("empty line range")
	}
	parts := strings.Split(spec, "-")
	if len(parts) > 2 {
		return LineRange{}, fmt.Errorf("invalid --lines range %q: expected M-N", spec)
	}
	start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || start < 1 {
		return LineRange{}, fmt.Errorf("invalid --lines start in %q: must be >= 1", spec)
	}
	if len(parts) == 1 {
		return LineRange{Enabled: true, Start: start, End: start}, nil
	}
	endStr := strings.TrimSpace(parts[1])
	if endStr == "" {
		return LineRange{Enabled: true, Start: start, End: 0}, nil
	}
	end, err := strconv.Atoi(endStr)
	if err != nil || end < start {
		return LineRange{}, fmt.Errorf("invalid --lines end in %q: must be >= %d", spec, start)
	}
	return LineRange{Enabled: true, Start: start, End: end}, nil
}

// ParsePluginToggles parses a comma-separated plugin toggle list such as "epub,-csv_table,!pdf_visual".
// Tokens prefixed with '-' or '!' disable the plugin; '+' or bare tokens enable it.
// Special token "none" expands to "-all".
func ParsePluginToggles(spec string) ([]PluginToggle, error) {
	var out []PluginToggle
	for _, raw := range strings.Split(spec, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if strings.ContainsRune(tok, 0) {
			return nil, errors.New("invalid NUL byte in plugin specification")
		}
		if strings.EqualFold(tok, "none") {
			out = append(out, PluginToggle{ID: "all", Enabled: false})
			continue
		}
		enabled := true
		switch tok[0] {
		case '-', '!':
			enabled = false
			tok = strings.TrimSpace(tok[1:])
		case '+':
			tok = strings.TrimSpace(tok[1:])
		}
		id := strings.ToLower(tok)
		if id == "" {
			return nil, fmt.Errorf("empty plugin name in %q", spec)
		}
		out = append(out, PluginToggle{ID: id, Enabled: enabled})
	}
	return out, nil
}

func parseBoolEnv(v string) *bool {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return nil
	}
	switch v {
	case "1", "true", "yes", "on":
		b := true
		return &b
	case "0", "false", "no", "off":
		b := false
		return &b
	default:
		return nil
	}
}

// UsageText returns the concise CLI help string.
func UsageText(version string) string {
	return fmt.Sprintf(`filelens (fl) %s — fast terminal file viewer & inspector

Usage:
  fl [flags] [file...]
  cmd | fl [flags]

Modes:
  (default)          Interactive pager, zip inspector, image viewer, or audio card
  -m, --meta         Print unified metadata summary and exit
  --json             Print metadata as JSON (implies -m)
  --cat              Print highlighted content to stdout and exit
  --graph            Print read-only directory graph as JSON and exit
  --lines M-N        Pane mode: print 1-based line range M-N and exit
  --list-plugins     List registered plugins and config state, then exit

Flags:
  -b, --browse       Browse mode: Left/Right step sibling files, Home/u opens parent dir
  -a, --all          With --graph, include hidden dotfiles and dot-directories
  --depth N          With --graph, max directory depth (default 4; 0 = unlimited)
  --peek N           With --graph, include up to N leading UTF-8 lines per text file
  --peek-bytes N     With --graph, max peek bytes per file (default 2048)
  --max-nodes N      With --graph, stop after N nodes (default 10000)
  --max-bytes N      With --graph, cap total embedded peek bytes (default 16777216)
  --ocr              Extract OCR text via picgrep in --cat and -m/--meta modes
  --plugins LIST     Override enabled plugins (e.g. epub,-csv_table; press P in TUI)
  --upgrade          Self-upgrade to the latest verified GitHub release
  --from-source      With --upgrade, build from pinned release tag via go install
  --require-attestation  With --upgrade, fail if provenance attestation is unavailable
  -n, --line-numbers Show line numbers (default true; -N to hide)
  -w, --wrap         Word-wrap long lines
  -R, --raw-ansi     Pass through ANSI SGR color sequences
  --mouse            Enable SGR mouse click/scroll
  --mask-secrets     Mask secret values in .env / properties files
  --csv-table        Open CSV/TSV files as aligned Unicode tables (default true)
  --theme NAME       Color theme: dark (default) or light
  --icons MODE       Icon mode: auto (default), nerd, unicode, or none
  --tabsize N        Tab width 1-16 (default 4)
  --no-color         Disable colors (also respects NO_COLOR)
  --debug            Write diagnostic logs to stderr
  -V, --version      Print version and exit
  -h, --help         Show this help

Environment (12-factor):
  NO_COLOR, FILELENS_THEME, FILELENS_TABSIZE, FILELENS_MOUSE,
  FILELENS_LINE_NUMBERS, FILELENS_WRAP, FILELENS_BROWSE,
  FILELENS_CSV_TABLE, FILELENS_MASK_SECRETS, FILELENS_RAW_ANSI,
  FILELENS_ICONS, FILELENS_OCR, FILELENS_PICGREP, FILELENS_PLUGINS,
  FILELENS_GRAPH, FILELENS_GRAPH_DEPTH, FILELENS_GRAPH_PEEK,
  FILELENS_GRAPH_PEEK_BYTES, FILELENS_GRAPH_MAX_NODES, FILELENS_GRAPH_MAX_BYTES,
  FILELENS_CONFIG, FILELENS_MEM_LIMIT (MiB, default 512)
`, version)
}
