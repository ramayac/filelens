package archive

import (
	"archive/zip"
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
	l := &Listing{
		Name:         name,
		Kind:         "ZIP",
		Comment:      r.Comment,
		Entries:      make([]Entry, 0, limit),
		TotalEntries: total,
		Truncated:    truncated,
		readEntryFn: func(target string) ([]byte, error) {
			for _, f := range r.File {
				if f.Name == target {
					rc, err := f.Open()
					if err != nil {
						return nil, err
					}
					defer rc.Close()
					return io.ReadAll(io.LimitReader(rc, maxEntryReadBytes))
				}
			}
			return nil, fmt.Errorf("entry not found: %s", target)
		},
	}
	for i := 0; i < limit; i++ {
		f := r.File[i]
		e := Entry{
			Name:             f.Name,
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
	fmt.Fprintf(w, "%-10s %10s %10s %6s  %-16s  %s\n", "MODE", "SIZE", "PACKED", "RATIO", "MODIFIED", "NAME")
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
		fmt.Fprintf(w, "%-10s %10s %10s %6s  %-16s  %s\n",
			e.Mode.String(),
			HumanSize(e.UncompressedSize),
			HumanSize(e.CompressedSize),
			ratio,
			e.Modified.Format("2006-01-02 15:04"),
			name,
		)
	}
	return nil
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
func Run(tty *term.TTY, l *Listing, cfg config.Config, onOpen func(name string, data []byte) error) (nav.BrowseAction, error) {
	theme := lang.GetTheme(cfg.Theme)
	iconMode := term.ResolveIconMode(cfg.Icons, cfg.NoColor)
	selected := 0
	top := 0
	sortBy := sortPath
	filter := ""
	filtering := false
	statusMsg := ""
	showHelp := false

	entries := make([]Entry, len(l.Entries))
	copy(entries, l.Entries)

	applyFilterAndSort := func() []Entry {
		var out []Entry
		lowFilter := strings.ToLower(filter)
		for _, e := range entries {
			if lowFilter == "" || strings.Contains(strings.ToLower(e.Name), lowFilter) {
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
		if selected >= len(view) {
			selected = max(len(view)-1, 0)
		}
		margin := min(4, max((bodyH-1)/2, 0))
		if len(view) <= bodyH {
			top = 0
		} else {
			if selected < top+margin {
				top = max(selected-margin, 0)
			}
			if selected >= top+bodyH-margin {
				top = min(selected-bodyH+margin+1, len(view)-bodyH)
			}
		}

		scr := term.NewScreen(tty.Out())
		scr.BeginFrame()
		dst := scr.Buf()

		// Header
		if !cfg.NoColor {
			dst.WriteString(theme.StatusBar)
		}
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
		hdrCut, used := term.SliceCols(hdr, 0, w)
		dst.WriteString(hdrCut)
		if used < w {
			dst.WriteString(strings.Repeat(" ", w-used))
		}
		if !cfg.NoColor {
			dst.WriteString(term.Reset)
		}
		dst.WriteString("\r\n")

		// Rows
		if len(view) == 0 {
			emptyMsg := "  (empty archive)"
			if filter != "" {
				emptyMsg = fmt.Sprintf("  (no matches for %q)", filter)
			}
			for row := 0; row < bodyH; row++ {
				if row == bodyH/2 {
					if !cfg.NoColor {
						dst.WriteString("\x1b[38;5;244m")
					}
					cut, _ := term.SliceCols(emptyMsg, 0, w)
					dst.WriteString(cut)
					if !cfg.NoColor {
						dst.WriteString(term.Reset)
					}
				}
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		} else {
			for row := 0; row < bodyH; row++ {
				idx := top + row
				if idx >= len(view) {
					dst.WriteString(term.ClearEOL + "\r\n")
					continue
				}
				e := view[idx]
				marker := "  "
				if idx == selected {
					marker = "> "
					if !cfg.NoColor {
						dst.WriteString(term.ReverseOn)
					}
				}
				icon := term.FileIcon(e.Name, e.IsDir, false, iconMode)
				var line string
				if cfg.NoColor || idx == selected {
					line = fmt.Sprintf("%s%9s  %9s  %-16s  %s%s",
						marker, HumanSize(e.UncompressedSize), HumanSize(e.CompressedSize),
						e.Modified.Format("2006-01-02 15:04"), icon, e.Name)
				} else {
					dim := "\x1b[38;5;244m"
					nameDisp := term.HighlightSubstring(e.Name, filter, false)
					if e.IsDir {
						icon = "\x1b[1;38;5;81m" + icon + term.Reset
						nameDisp = "\x1b[1;38;5;81m" + nameDisp + term.Reset
					}
					line = fmt.Sprintf("%s%s%9s  %9s  %-16s%s  %s%s",
						marker, dim, HumanSize(e.UncompressedSize), HumanSize(e.CompressedSize),
						e.Modified.Format("2006-01-02 15:04"), term.Reset, icon, nameDisp)
				}
				cut, u := term.SliceCols(line, 0, w)
				dst.WriteString(cut)
				if idx == selected && u < w {
					dst.WriteString(strings.Repeat(" ", w-u))
				}
				if idx == selected && !cfg.NoColor {
					dst.WriteString(term.Reset)
				}
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		}

		// Footer
		if !cfg.NoColor {
			dst.WriteString(theme.StatusBar)
		}
		footer := " ?:help  Enter:inspect  y:copy  /:filter  s:sort  q:quit"
		if cfg.Browse {
			footer = " ?:help  Enter:inspect  ←/→:sibling  Home/u:dir  y:copy  /:filter  s:sort  q:quit"
		}
		if filtering {
			footer = "/" + filter + "_"
		} else if statusMsg != "" {
			footer = " " + statusMsg
		}
		fCut, fUsed := term.SliceCols(footer, 0, w)
		dst.WriteString(fCut)
		if fUsed < w {
			dst.WriteString(strings.Repeat(" ", w-fUsed))
		}
		if !cfg.NoColor {
			dst.WriteString(term.Reset)
		}
		dst.WriteString(term.ClearEOL)
		if showHelp {
			term.RenderOverlay(dst, w, h, "Archive Inspector Help", []string{
				"j / k, ↑ / ↓     Move cursor down / up",
				"Enter            Inspect entry in memory",
				"/                Filter entries by path",
				"s                Cycle sort (path, size, packed, date)",
				"y                Copy archive path (OSC 52)",
				"← / →            Prev / next sibling (Browse Mode)",
				"Home / u         Parent folder (Browse Mode)",
				"q / Esc          Quit",
			}, "Press ?, Esc, or q to close", cfg.NoColor)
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
		statusMsg = ""

		if showHelp {
			if ev.Kind == term.KeyCtrlC {
				return nav.BrowseQuit, nil
			}
			showHelp = false
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		}

		if filtering {
			switch ev.Kind {
			case term.KeyEsc, term.KeyCtrlC:
				filtering = false
			case term.KeyEnter:
				filtering = false
			case term.KeyBackspace:
				filter = term.TrimLastRune(filter)
				view = applyFilterAndSort()
				selected, top = 0, 0
			case term.KeyRune:
				filter += string(ev.Rune)
				view = applyFilterAndSort()
				selected, top = 0, 0
			}
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
			continue
		}

		switch ev.Kind {
		case term.KeyCtrlC, term.KeyEsc:
			return nav.BrowseQuit, nil
		case term.KeyHome:
			if cfg.Browse {
				return nav.BrowseParentDir, nil
			}
			return nav.BrowseQuit, nil
		case term.KeyLeft:
			if cfg.Browse {
				return nav.BrowsePrevSibling, nil
			}
		case term.KeyRight:
			if cfg.Browse {
				return nav.BrowseNextSibling, nil
			}
		case term.KeyUp, term.KeyMouseWheelUp:
			if selected > 0 {
				selected--
			}
		case term.KeyDown, term.KeyMouseWheelDown:
			if selected < len(view)-1 {
				selected++
			}
		case term.KeyPgUp:
			selected = max(selected-10, 0)
		case term.KeyPgDn:
			selected = min(selected+10, max(len(view)-1, 0))
		case term.KeyEnd:
			selected = max(len(view)-1, 0)
		case term.KeyEnter:
			if selected >= 0 && selected < len(view) && !view[selected].IsDir && onOpen != nil {
				e := view[selected]
				raw, err := l.ReadEntry(e.Name)
				if err != nil {
					statusMsg = "read error: " + err.Error()
				} else if err := onOpen(e.Name, raw); err != nil {
					statusMsg = "view error: " + err.Error()
				}
			}
		case term.KeyRune:
			switch ev.Rune {
			case 'q':
				return nav.BrowseQuit, nil
			case '?':
				showHelp = true
			case 'y':
				_ = term.CopyOSC52(tty.Out(), l.Name)
				statusMsg = "copied path: " + filepath.Base(l.Name)
			case 'u':
				if cfg.Browse {
					return nav.BrowseParentDir, nil
				}
			case 'j':
				if selected < len(view)-1 {
					selected++
				}
			case 'k':
				if selected > 0 {
					selected--
				}
			case 'g':
				selected = 0
			case 'G':
				selected = max(len(view)-1, 0)
			case '/':
				filtering = true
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
