package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/term"
)

const (
	maxEntryReadBytes = 32 * 1024 * 1024 // 32 MiB safety cap for in-memory preview
	// MaxEntries caps archive listing entries to defend against pathological 100M-entry archives.
	MaxEntries = 100_000
)

// Entry describes one file or directory inside a zip archive.
type Entry struct {
	Name             string
	lowerName        string
	IsDir            bool
	CompressedSize   uint64
	UncompressedSize uint64
	Modified         time.Time
	Mode             os.FileMode
}

// Listing holds read-only archive metadata (ZIP or ISO 9660).
type Listing struct {
	Name            string
	Kind            string // "ZIP" or "ISO"
	Comment         string
	VolumeID        string
	BlockSize       int
	Entries         []Entry
	TotalEntries    int
	Truncated       bool
	TotalCompressed uint64
	TotalRaw        uint64
	readEntryFn     func(name string) ([]byte, error)
	closer          io.Closer
}

// Close releases the underlying file handle if opened from disk.
func (l *Listing) Close() error {
	if l.closer != nil {
		return l.closer.Close()
	}
	return nil
}

// IsZip checks for ZIP magic bytes (PK\x03\x04 or empty archive PK\x05\x06).
func IsZip(head []byte) bool {
	if len(head) < 4 {
		return false
	}
	return head[0] == 'P' && head[1] == 'K' &&
		((head[2] == 0x03 && head[3] == 0x04) || (head[2] == 0x05 && head[3] == 0x06))
}

// Open reads the Central Directory of a zip file on disk without decompressing entries.
func Open(path string) (*Listing, error) {
	rc, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	l := buildListing(path, &rc.Reader)
	l.closer = rc
	return l, nil
}

// FromBytes reads a zip archive already in memory (e.g. nested zip).
func FromBytes(name string, data []byte) (*Listing, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	return buildListing(name, r), nil
}

func buildListing(name string, r *zip.Reader) *Listing {
	total := len(r.File)
	limit := total
	truncated := false
	if limit > MaxEntries {
		limit = MaxEntries
		truncated = true
	}
	fileMap := make(map[string]*zip.File, limit)
	l := &Listing{
		Name:         name,
		Kind:         "ZIP",
		Comment:      r.Comment,
		Entries:      make([]Entry, 0, limit),
		TotalEntries: total,
		Truncated:    truncated,
		readEntryFn: func(target string) ([]byte, error) {
			f, ok := fileMap[target]
			if !ok {
				return nil, fmt.Errorf("entry not found: %s", target)
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxEntryReadBytes))
		},
	}
	for i := 0; i < limit; i++ {
		f := r.File[i]
		fileMap[f.Name] = f
		e := Entry{
			Name:             f.Name,
			lowerName:        strings.ToLower(f.Name),
			IsDir:            f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/"),
			CompressedSize:   f.CompressedSize64,
			UncompressedSize: f.UncompressedSize64,
			Modified:         f.Modified,
			Mode:             f.Mode(),
		}
		l.Entries = append(l.Entries, e)
		l.TotalCompressed += e.CompressedSize
		l.TotalRaw += e.UncompressedSize
	}
	return l
}

// ReadEntry decompresses/reads a single entry strictly in-memory for read-only inspection.
func (l *Listing) ReadEntry(name string) ([]byte, error) {
	if l.readEntryFn == nil {
		return nil, fmt.Errorf("archive reader unavailable")
	}
	return l.readEntryFn(name)
}

// RenderCat writes a clean, tab-aligned zip listing for pipe/cat mode.
func RenderCat(w io.Writer, l *Listing, noColor bool) error {
	bw := bufio.NewWriterSize(w, 32*1024)
	fmt.Fprintf(bw, "%-10s %10s %10s %6s  %-16s  %s\n", "MODE", "SIZE", "PACKED", "RATIO", "MODIFIED", "NAME")
	for _, e := range l.Entries {
		ratio := "-"
		if e.UncompressedSize > 0 {
			pct := 100.0 - (float64(e.CompressedSize)*100.0)/float64(e.UncompressedSize)
			ratio = fmt.Sprintf("%4.0f%%", pct)
		}
		name := e.Name
		if !noColor && e.IsDir {
			name = "\x1b[1;38;5;81m" + name + "\x1b[0m"
		}
		fmt.Fprintf(bw, "%-10s %10s %10s %6s  %-16s  %s\n",
			e.Mode.String(),
			HumanSize(e.UncompressedSize),
			HumanSize(e.CompressedSize),
			ratio,
			e.Modified.Format("2006-01-02 15:04"),
			name,
		)
	}
	return bw.Flush()
}

type sortMode uint8

const (
	sortPath sortMode = iota
	sortSize
	sortPacked
	sortDate
)

func (s sortMode) String() string {
	switch s {
	case sortSize:
		return "size"
	case sortPacked:
		return "packed"
	case sortDate:
		return "date"
	default:
		return "path"
	}
}

// Run starts the interactive read-only zip/ISO inspector TUI.
// Pressing Enter on a file invokes onOpen(entryName, entryBytes).
func Run(tty *term.TTY, l *Listing, cfg config.Config, multiFile bool, onOpen func(name string, data []byte) error) (nav.BrowseAction, error) {
	theme := lang.GetTheme(cfg.Theme)
	iconMode := term.ResolveIconMode(cfg.Icons, cfg.NoColor)
	scr := term.NewScreen(tty.Out())
	var ls term.ListState
	sortBy := sortPath

	entries := make([]Entry, len(l.Entries))
	for i, e := range l.Entries {
		if e.lowerName == "" {
			e.lowerName = strings.ToLower(e.Name)
		}
		entries[i] = e
	}

	applyFilterAndSort := func() []Entry {
		out := make([]Entry, 0, len(entries))
		lowFilter := strings.ToLower(ls.Filter)
		for _, e := range entries {
			if lowFilter == "" || strings.Contains(e.lowerName, lowFilter) {
				out = append(out, e)
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			switch sortBy {
			case sortSize:
				return out[i].UncompressedSize > out[j].UncompressedSize
			case sortPacked:
				return out[i].CompressedSize > out[j].CompressedSize
			case sortDate:
				return out[i].Modified.After(out[j].Modified)
			default:
				return out[i].Name < out[j].Name
			}
		})
		return out
	}

	view := applyFilterAndSort()

	render := func() error {
		w, h := tty.Size()
		bodyH := max(h-2, 1)
		ls.Clamp(len(view), bodyH)

		scr.BeginFrame()
		dst := scr.Buf()

		kind := l.Kind
		if kind == "" {
			kind = "ZIP"
		}
		truncTag := ""
		if l.Truncated {
			truncTag = fmt.Sprintf(" [truncated %d/%d]", len(l.Entries), l.TotalEntries)
		}
		hdr := fmt.Sprintf(" %s: %s (%d entries, %s -> %s)%s [sort:%s]",
			kind, filepath.Base(l.Name), len(view), HumanSize(l.TotalRaw), HumanSize(l.TotalCompressed), truncTag, sortBy)
		term.WriteBar(dst, hdr, w, theme.StatusBar, cfg.NoColor)
		dst.WriteString("\r\n")

		if len(view) == 0 {
			emptyMsg := "  (empty archive)"
			if ls.Filter != "" {
				emptyMsg = fmt.Sprintf("  (no matches for %q)", ls.Filter)
			}
			term.WriteEmptyBody(dst, emptyMsg, w, bodyH, cfg.NoColor)
		} else {
			for row := 0; row < bodyH; row++ {
				idx := ls.Top + row
				if idx >= len(view) {
					dst.WriteString(term.ClearEOL + "\r\n")
					continue
				}
				e := view[idx]
				icon := term.FileIcon(e.Name, e.IsDir, false, iconMode)
				rawSz := HumanSize(e.UncompressedSize)
				pakSz := HumanSize(e.CompressedSize)
				modStr := e.Modified.Format("2006-01-02 15:04")
				plainBody := fmt.Sprintf("%9s  %9s  %-16s  %s%s", rawSz, pakSz, modStr, icon, e.Name)
				colorBody := plainBody
				if !cfg.NoColor && idx != ls.Selected {
					nameDisp := term.HighlightSubstring(e.Name, ls.Filter, false)
					cIcon := icon
					if e.IsDir {
						cIcon = "\x1b[1;38;5;81m" + icon + term.Reset
						nameDisp = "\x1b[1;38;5;81m" + nameDisp + term.Reset
					}
					colorBody = fmt.Sprintf("\x1b[38;5;244m%9s  %9s  %-16s%s  %s%s",
						rawSz, pakSz, modStr, term.Reset, cIcon, nameDisp)
				}
				ls.WriteRow(dst, w, idx, plainBody, colorBody, cfg.NoColor)
			}
		}

		footer := " ?:help  Enter:inspect  y:copy  /:filter  s:sort  q:quit"
		if cfg.Browse {
			footer = " ?:help  Enter:inspect  ←/→:sibling  Home/u:dir  y:copy  /:filter  s:sort  q:quit"
		}
		if multiFile {
			footer = " {/}:file " + footer
		}
		if ls.Filtering {
			footer = "/" + ls.Filter + "_"
		} else if ls.StatusMsg != "" {
			footer = " " + ls.StatusMsg
		}
		term.WriteBar(dst, footer, w, theme.StatusBar, cfg.NoColor)
		dst.WriteString(term.ClearEOL)
		if ls.ShowHelp {
			helpLines := []string{
				"j / k, ↑ / ↓     Move cursor down / up",
				"Enter            Inspect entry in memory",
				"/                Filter entries by path",
				"s                Cycle sort (path, size, packed, date)",
				"y                Copy archive path (OSC 52)",
				"← / →            Prev / next sibling (Browse Mode)",
				"Home / u         Parent folder (Browse Mode)",
			}
			if multiFile {
				helpLines = append(helpLines, "{ / }            Prev / next CLI file")
			}
			helpLines = append(helpLines, "P                Open Plugins & Mods drawer")
			helpLines = append(helpLines, "q / Esc          Quit")
			term.RenderOverlay(dst, w, h, "Archive Inspector Help", helpLines, "Press ?, Esc, or q to close", cfg.NoColor)
		}
		return scr.EndFrame()
	}

	if err := render(); err != nil {
		return nav.BrowseQuit, err
	}

	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		var ev term.KeyEvent
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		case k, ok := <-keyCh:
			if !ok {
				return nav.BrowseQuit, nil
			}
			ev = k
		}
		ls.StatusMsg = ""

		if ls.ShowHelp {
			if ev.Kind == term.KeyCtrlC {
				return nav.BrowseQuit, nil
			}
			ls.ShowHelp = false
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		}

		if ls.Filtering {
			if ls.HandleFilterKey(ev) {
				view = applyFilterAndSort()
			}
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		}

		if act, ok := nav.MatchBrowseKey(ev, cfg.Browse, multiFile, false); ok {
			return act, nil
		}
		if ls.HandleNavKey(ev, len(view)) {
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		}
		switch ev.Kind {
		case term.KeyEnter:
			if ls.Selected >= 0 && ls.Selected < len(view) && !view[ls.Selected].IsDir && onOpen != nil {
				e := view[ls.Selected]
				raw, err := l.ReadEntry(e.Name)
				if err != nil {
					ls.StatusMsg = "read error: " + err.Error()
				} else if err := onOpen(e.Name, raw); err != nil {
					ls.StatusMsg = "view error: " + err.Error()
				}
			}
		case term.KeyRune:
			switch ev.Rune {
			case 'y':
				_ = term.CopyOSC52(tty.Out(), l.Name)
				ls.StatusMsg = "copied path: " + filepath.Base(l.Name)
			case 's':
				sortBy = (sortBy + 1) % 4
				view = applyFilterAndSort()
			}
		}
		if err := render(); err != nil {
			return nav.BrowseQuit, err
		}
	}
}

// HumanSize formats a byte count into a compact human-readable string.
func HumanSize(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(b)/float64(div), "KMGTPE"[exp])
}
