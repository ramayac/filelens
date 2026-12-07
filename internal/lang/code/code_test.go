package code

import (
	"testing"

	"github.com/ramayac/filelens/internal/lang"
)

func hasKind(spans []lang.Span, kind lang.TokenKind) bool {
	for _, s := range spans {
		if s.Kind == kind {
			return true
		}
	}
	return false
}

func TestCodeLanguagesMatchAndLex(t *testing.T) {
	reg := lang.NewRegistry(All()...)

	cases := []struct {
		file      string
		firstLine string
		sample    string
		wantLang  string
		wantKinds []lang.TokenKind
	}{
		{
			file:      "deploy.sh",
			firstLine: "#!/usr/bin/env bash",
			sample:    `export PATH="$HOME/bin" # comment`,
			wantLang:  "Shell",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkString, lang.TkComment},
		},
		{
			file:      "run-script",
			firstLine: "#!/bin/bash",
			sample:    `if [ -n "${FOO}" ]; then echo "ok"; fi`,
			wantLang:  "Shell",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkType, lang.TkString},
		},
		{
			file:      "ci.yml",
			sample:    `  enabled: true # flag`,
			wantLang:  "YAML",
			wantKinds: []lang.TokenKind{lang.TkKey, lang.TkKeyword, lang.TkComment},
		},
		{
			file:      "app.py",
			sample:    `@dataclass`,
			wantLang:  "Python",
			wantKinds: []lang.TokenKind{lang.TkDirective},
		},
		{
			file:      "script",
			firstLine: "#!/usr/bin/env python3",
			sample:    `def greet(name: str) -> None: return "hi"`,
			wantLang:  "Python",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkType, lang.TkString},
		},
		{
			file:      "app.spec.ts",
			sample:    `export interface User { id: number; name: string }`,
			wantLang:  "TypeScript",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkType},
		},
		{
			file:      "sketch.js",
			sample:    `function setup() { createCanvas(400, 400); background(220); }`,
			wantLang:  "JavaScript",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkType, lang.TkNumber},
		},
		{
			file:      "Main.java",
			sample:    `@Override public final String run(int n) { return "ok"; }`,
			wantLang:  "Java",
			wantKinds: []lang.TokenKind{lang.TkDirective, lang.TkKeyword, lang.TkType, lang.TkString},
		},
		{
			file:      "boids.pde",
			sample:    `void draw() { background(0); ellipse(mouseX, mouseY, 20, 20); }`,
			wantLang:  "Processing",
			wantKinds: []lang.TokenKind{lang.TkType, lang.TkNumber},
		},
		{
			file:      "styles.css",
			sample:    `  color: #ff00aa; margin: 12px !important; /* note */`,
			wantLang:  "CSS",
			wantKinds: []lang.TokenKind{lang.TkKey, lang.TkNumber, lang.TkKeyword, lang.TkComment},
		},
		{
			file:      "flake.nix",
			sample:    `let pkgs = import inputs.nixpkgs {}; in pkgs.hello # nix`,
			wantLang:  "Nix",
			wantKinds: []lang.TokenKind{lang.TkKeyword, lang.TkType, lang.TkComment},
		},
		{
			file:      "filelens.spec",
			sample:    `%build`,
			wantLang:  "RPM Spec",
			wantKinds: []lang.TokenKind{lang.TkDirective},
		},
		{
			file:      "filelens.spec",
			sample:    `Name: filelens %{version}`,
			wantLang:  "RPM Spec",
			wantKinds: []lang.TokenKind{lang.TkKey, lang.TkAttr},
		},
	}

	for _, tc := range cases {
		detected := reg.Detect(tc.file, []byte(tc.firstLine))
		if detected.Name() != tc.wantLang {
			t.Errorf("Detect(%q) = %q, want %q", tc.file, detected.Name(), tc.wantLang)
			continue
		}
		spans, _ := detected.LexLine([]byte(tc.sample), 0, nil)
		for _, wk := range tc.wantKinds {
			if !hasKind(spans, wk) {
				t.Errorf("%s LexLine(%q) missing token kind %d; got %+v", tc.wantLang, tc.sample, wk, spans)
			}
		}
	}
}

func TestMultilineStatesInCodeLexers(t *testing.T) {
	// Python triple-quoted docstring across lines
	py := Python()
	_, st := py.LexLine([]byte(`"""open docstring`), 0, nil)
	if st == stNone {
		t.Fatal("expected Python multiline string state")
	}
	spans, st := py.LexLine([]byte(`still inside`), st, nil)
	if st == stNone || !hasKind(spans, lang.TkString) {
		t.Fatalf("expected TkString inside docstring, got spans=%+v st=%d", spans, st)
	}
	_, st = py.LexLine([]byte(`close"""`), st, nil)
	if st != stNone {
		t.Fatal("expected Python multiline string to close")
	}

	// Nix ''...'' multiline string
	nx := Nix()
	_, st = nx.LexLine([]byte(`script = ''`), 0, nil)
	if st == stNone {
		t.Fatal("expected Nix multiline string state")
	}
	_, st = nx.LexLine([]byte(`'';`), st, nil)
	if st != stNone {
		t.Fatal("expected Nix multiline string to close")
	}

	// CSS /* ... */ block comment
	css := CSS()
	_, st = css.LexLine([]byte(`/* open`), 0, nil)
	if st == stNone {
		t.Fatal("expected CSS block comment state")
	}
	_, st = css.LexLine([]byte(`close */`), st, nil)
	if st != stNone {
		t.Fatal("expected CSS block comment to close")
	}
}
