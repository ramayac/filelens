package torrent

import (
	"strings"
	"testing"
)

func TestParseMultiFileTorrent(t *testing.T) {
	// Minimal valid bencoded multi-file torrent
	raw := []byte("d" +
		"8:announce27:https://tracker.example/ann" +
		"7:comment13:filelens test" +
		"10:created by8:filelens" +
		"13:creation datei1700000000e" +
		"4:infod" +
		"5:filesl" +
		"d6:lengthi1024e4:pathl4:docs9:README.mdee" +
		"d6:lengthi2048e4:pathl7:app.binee" +
		"e" +
		"4:name11:my-release1" +
		"12:piece lengthi262144e" +
		"6:pieces20:01234567890123456789" +
		"ee")

	if !Sniff("release.torrent", raw) {
		t.Fatal("expected Sniff=true")
	}
	info, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if info.Name != "my-release1" || info.TotalSize != 3072 || len(info.Files) != 2 {
		t.Fatalf("unexpected torrent info: %+v", info)
	}
	if len(info.InfoHash) != 40 {
		t.Errorf("expected 40-char SHA1 InfoHash, got %q", info.InfoHash)
	}
	if info.Files[0].Path != "docs/README.md" || info.Files[1].Path != "app.bin" {
		t.Errorf("unexpected file paths: %+v", info.Files)
	}

	summary := string(RenderSummary(info))
	if !strings.Contains(summary, "InfoHash:") || !strings.Contains(summary, "docs/README.md") {
		t.Errorf("unexpected summary:\n%s", summary)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("d4:infod6:lengthi1e4:name1:a12:piece lengthi1e6:pieces20:01234567890123456789ee"))
	f.Add([]byte("l1:a1:be"))
	f.Add([]byte("i-42e"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if info, err := Parse(data); err == nil && info != nil {
			_ = RenderSummary(info)
		}
	})
}
