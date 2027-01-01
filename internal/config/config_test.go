package config

import (
	"strings"
	"testing"
)

func TestParseDefaultsAndEnv(t *testing.T) {
	env := map[string]string{
		"NO_COLOR":              "1",
		"FILELENS_THEME":        "light",
		"FILELENS_TABSIZE":      "8",
		"FILELENS_MOUSE":        "true",
		"FILELENS_LINE_NUMBERS": "0",
		"FILELENS_WRAP":         "yes",
		"FILELENS_MASK_SECRETS": "true",
		"FILELENS_RAW_ANSI":     "1",
		"FILELENS_OCR":          "true",
		"FILELENS_PICGREP":      "/opt/bin/picgrep",
	}
	cfg, err := Parse([]string{"main.go"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.MaskSecrets || !cfg.RawANSI || !cfg.OCR || cfg.PicgrepBin != "/opt/bin/picgrep" {
		t.Errorf("expected MaskSecrets, RawANSI, OCR, and PicgrepBin from env, got %+v", cfg)
	}
	if !cfg.NoColor {
		t.Error("expected NoColor from NO_COLOR")
	}
	if cfg.Theme != "light" {
		t.Errorf("expected light theme, got %q", cfg.Theme)
	}
	if cfg.TabSize != 8 {
		t.Errorf("expected tabsize 8, got %d", cfg.TabSize)
	}
	if !cfg.Mouse {
		t.Error("expected Mouse=true")
	}
	if cfg.LineNumbers {
		t.Error("expected LineNumbers=false")
	}
	if !cfg.Wrap {
		t.Error("expected Wrap=true")
	}
	if len(cfg.Files) != 1 || cfg.Files[0] != "main.go" {
		t.Errorf("unexpected files: %v", cfg.Files)
	}
}

func TestParseFlagsOverrideEnv(t *testing.T) {
	env := map[string]string{"FILELENS_THEME": "light", "FILELENS_TABSIZE": "8"}
	cfg, err := Parse([]string{"--theme", "dark", "--tabsize", "2", "--lines", "10-25", "-N", "--json", "a.json"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Theme != "dark" || cfg.TabSize != 2 {
		t.Errorf("flags did not override env: theme=%q tab=%d", cfg.Theme, cfg.TabSize)
	}
	if !cfg.Pane.Enabled || cfg.Pane.Start != 10 || cfg.Pane.End != 25 {
		t.Errorf("unexpected pane range: %+v", cfg.Pane)
	}
	if cfg.LineNumbers {
		t.Error("expected -N to hide line numbers")
	}
	if !cfg.MetaOnly || !cfg.JSONOutput {
		t.Error("expected --json to imply MetaOnly")
	}
	// --upgrade --json must NOT flip MetaOnly on so upgrade emits VerificationReport JSON.
	upCfg, err := Parse([]string{"--upgrade", "--json"}, nil)
	if err != nil || !upCfg.Upgrade || !upCfg.JSONOutput || upCfg.MetaOnly {
		t.Errorf("expected --upgrade --json without MetaOnly, got %+v err=%v", upCfg, err)
	}
	// --list-plugins --json must NOT flip MetaOnly on either.
	lpCfg, err := Parse([]string{"--list-plugins", "--json"}, nil)
	if err != nil || !lpCfg.ListPlugins || !lpCfg.JSONOutput || lpCfg.MetaOnly {
		t.Errorf("expected --list-plugins --json without MetaOnly, got %+v err=%v", lpCfg, err)
	}
}

func TestParseLineRangeErrors(t *testing.T) {
	bad := []string{"", "0-5", "10-5", "abc", "1-2-3", "-5"}
	for _, s := range bad {
		if _, err := ParseLineRange(s); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
	lr, err := ParseLineRange("5-")
	if err != nil || !lr.Enabled || lr.Start != 5 || lr.End != 0 {
		t.Errorf("unexpected open-ended range: %+v, err=%v", lr, err)
	}
	lr, err = ParseLineRange("7")
	if err != nil || !lr.Enabled || lr.Start != 7 || lr.End != 7 {
		t.Errorf("unexpected single-line range: %+v, err=%v", lr, err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	if _, err := Parse([]string{"--tabsize", "0"}, nil); err == nil {
		t.Error("expected error for tabsize 0")
	}
	if _, err := Parse([]string{"--theme", "neon"}, nil); err == nil {
		t.Error("expected error for unknown theme")
	}
	if _, err := Parse([]string{"--icons", "emoji"}, nil); err == nil {
		t.Error("expected error for unknown icons mode")
	}
	if cfgI, err := Parse([]string{"--icons", "nerd"}, nil); err != nil || cfgI.Icons != "nerd" {
		t.Errorf("expected Icons=nerd, got %+v err=%v", cfgI, err)
	}
	cfg, err := Parse([]string{"-h"}, nil)
	if err != nil || !cfg.ShowHelp {
		t.Errorf("expected ShowHelp=true, err=nil; got %+v, %v", cfg, err)
	}
}

func TestUsageTextCoversAllFlagsAndEnv(t *testing.T) {
	u := UsageText("v0.3.0")
	for _, want := range []string{
		"--meta", "--json", "--cat", "--lines", "--browse",
		"--ocr", "--plugins", "--list-plugins",
		"--upgrade", "--from-source", "--require-attestation",
		"--line-numbers", "--wrap", "--raw-ansi", "--mouse",
		"--mask-secrets", "--csv-table", "--theme", "--icons", "--tabsize",
		"--no-color", "--debug", "--version", "--help",
		"NO_COLOR", "FILELENS_THEME", "FILELENS_TABSIZE",
		"FILELENS_MOUSE", "FILELENS_LINE_NUMBERS", "FILELENS_WRAP",
		"FILELENS_BROWSE", "FILELENS_CSV_TABLE", "FILELENS_MASK_SECRETS",
		"FILELENS_RAW_ANSI", "FILELENS_ICONS", "FILELENS_OCR",
		"FILELENS_PICGREP", "FILELENS_PLUGINS",
		"FILELENS_CONFIG", "FILELENS_MEM_LIMIT",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("UsageText missing %q (help text drifted from config)", want)
		}
	}
}

// FuzzParseArgs fuzzes CLI arguments and FILELENS_* environment variables to ensure Parse never panics.
func FuzzParseArgs(f *testing.F) {
	f.Add("-m --json file.go", "dark", "4", "1")
	f.Add("--lines 10-20 -w -R", "light", "8", "0")
	f.Add("--tabsize 999 --theme ???", "", "", "")
	f.Add("-h", "1", "abc", "true")
	f.Fuzz(func(t *testing.T, rawArgs, theme, tabsize, noColor string) {
		args := strings.Fields(rawArgs)
		env := map[string]string{
			"FILELENS_THEME":   theme,
			"FILELENS_TABSIZE": tabsize,
			"NO_COLOR":         noColor,
		}
		_, _ = Parse(args, func(k string) string { return env[k] })
	})
}

func TestParsePluginToggles(t *testing.T) {
	env := map[string]string{"FILELENS_PLUGINS": "none,+epub"}
	cfg, err := Parse([]string{"--plugins", "-csv_table, !pdf_visual , audio"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected Parse error: %v", err)
	}
	want := []PluginToggle{
		{ID: "all", Enabled: false},
		{ID: "epub", Enabled: true},
		{ID: "csv_table", Enabled: false},
		{ID: "pdf_visual", Enabled: false},
		{ID: "audio", Enabled: true},
	}
	if len(cfg.PluginToggles) != len(want) {
		t.Fatalf("got %+v, want %+v", cfg.PluginToggles, want)
	}
	for i := range want {
		if cfg.PluginToggles[i] != want[i] {
			t.Errorf("toggle[%d] = %+v, want %+v", i, cfg.PluginToggles[i], want[i])
		}
	}

	for _, bad := range []string{"-", "!", "+", "epub,\x00bad"} {
		if _, err := ParsePluginToggles(bad); err == nil {
			t.Errorf("expected error for invalid plugin spec %q", bad)
		}
	}
}

func TestParseGraphFlagsAndEnv(t *testing.T) {
	env := map[string]string{
		"FILELENS_GRAPH":            "1",
		"FILELENS_GRAPH_DEPTH":      "2",
		"FILELENS_GRAPH_PEEK":       "10",
		"FILELENS_GRAPH_PEEK_BYTES": "1024",
		"FILELENS_GRAPH_MAX_NODES":  "500",
		"FILELENS_GRAPH_MAX_BYTES":  "65536",
	}
	cfg, err := Parse([]string{"-a", "./src"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !cfg.Graph || !cfg.GraphAll || !cfg.GraphDepthSet || cfg.GraphDepth != 2 ||
		cfg.GraphPeek != 10 || cfg.GraphPeekBytes != 1024 ||
		cfg.GraphMaxNodes != 500 || cfg.GraphMaxBytes != 65536 {
		t.Fatalf("unexpected graph config: %+v", cfg)
	}

	// CLI flags override env; --graph --json does not force MetaOnly
	cfg2, err := Parse([]string{"--graph", "--json", "--depth", "0", "--peek", "5", "--max-nodes", "100"}, nil)
	if err != nil {
		t.Fatalf("Parse CLI override failed: %v", err)
	}
	if !cfg2.Graph || cfg2.MetaOnly || !cfg2.GraphDepthSet || cfg2.GraphDepth != 0 || cfg2.GraphPeek != 5 || cfg2.GraphMaxNodes != 100 {
		t.Fatalf("unexpected CLI graph config: %+v", cfg2)
	}

	for _, bad := range [][]string{
		{"--depth", "-1"},
		{"--peek", "-1"},
		{"--peek-bytes", "0"},
		{"--max-nodes", "0"},
		{"--max-bytes", "0"},
	} {
		if _, err := Parse(bad, nil); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}
