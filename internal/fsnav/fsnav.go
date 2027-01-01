package fsnav

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

// MaxEntries caps directory listings to protect against huge directories.
const MaxEntries = 100_000

// Entry represents one file or subdirectory in a read-only directory listing.
type Entry struct {
	Name       string
	lowerName  string
	Path       string
	IsDir      bool
	Size       int64
	ModTime    time.Time
	Mode       os.FileMode
	statLoaded bool
	dirEntry   os.DirEntry
}

func (e *Entry) ensureStat() {
	if e.statLoaded {
		return
	}
	e.statLoaded = true
	if e.dirEntry != nil {
		if fi, err := e.dirEntry.Info(); err == nil {
			e.IsDir = fi.IsDir()
			e.Size = fi.Size()
			e.ModTime = fi.ModTime()
			e.Mode = fi.Mode()
		}
		e.dirEntry = nil
	}
}

const lazyStatThreshold = 1000

// ListDir reads dir (strictly read-only), returning sorted entries (dirs first) and whether truncated.
// For directories larger than lazyStatThreshold entries, per-file stat is deferred until rendered
// or sorted by size/date so 20k-50k file directories open instantly.
func ListDir(dir string, showHidden bool) ([]Entry, bool, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, false, err
	}
	dirEntries, err := os.ReadDir(absDir)
	if err != nil {
		return nil, false, err
	}

	truncated := false
	limit := len(dirEntries)
	if limit > MaxEntries {
		limit = MaxEntries
		truncated = true
	}
	lazy := limit > lazyStatThreshold

	out := make([]Entry, 0, limit)
	for i := 0; i < limit; i++ {
		de := dirEntries[i]
		name := de.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(absDir, name)
		e := Entry{
			Name:      name,
			lowerName: strings.ToLower(name),
			Path:      full,
			IsDir:     de.IsDir(),
			Mode:      de.Type(),
			dirEntry:  de,
		}
		if !lazy {
			fi, err := de.Info()
			if err != nil {
				continue
			}
			e.IsDir = fi.IsDir()
			e.Size = fi.Size()
			e.ModTime = fi.ModTime()
			e.Mode = fi.Mode()
			e.statLoaded = true
			e.dirEntry = nil
		}
		out = append(out, e)
	}
	sortEntries(out, sortName)
	return out, truncated, nil
}

// Siblings returns all safe, readable regular-file siblings in filePath's directory
// and the index of filePath within that slice (or -1 if not found).
// Uses os.DirEntry.Type() to avoid stat storms on 20k-50k file directories.
func Siblings(filePath string, showHidden bool) ([]string, int) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return nil, -1
	}
	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	if strings.HasPrefix(base, ".") {
		showHidden = true
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, -1
	}
	limit := min(len(dirEntries), MaxEntries)

	type sibItem struct {
		path  string
		lower string
	}
	items := make([]sibItem, 0, limit)
	for i := 0; i < limit; i++ {
		de := dirEntries[i]
		name := de.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if de.IsDir() {
			continue
		}
		full := filepath.Join(dir, name)
		typ := de.Type()
		if !typ.IsRegular() {
			// Only stat symlinks or non-regular entries to validate safety.
			if typ&os.ModeSymlink != 0 || typ == 0 {
				fi, err := os.Stat(full)
				if err != nil || fi.IsDir() || buffer.ValidatePathMode(full, fi) != nil {
					continue
				}
			} else {
				continue
			}
		}
		items = append(items, sibItem{path: full, lower: strings.ToLower(name)})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].lower < items[j].lower
	})
	files := make([]string, len(items))
	curIdx := -1
	for i, it := range items {
		files[i] = it.path
		if it.path == absPath {
			curIdx = i
		}
	}
	return files, curIdx
}

// StepSibling returns the next (delta=+1) or previous (delta=-1) sibling file (wrapping around),
// along with its 1-based position and total sibling count.
func StepSibling(filePath string, delta int, showHidden bool) (nextPath string, pos int, total int, ok bool) {
	sibs, idx := Siblings(filePath, showHidden)
	if len(sibs) == 0 || idx < 0 {
		return "", 0, 0, false
	}
	nextIdx := (idx + delta + len(sibs)) % len(sibs)
	return sibs[nextIdx], nextIdx + 1, len(sibs), true
}

// NearestExistingDir walks upward from dir until it finds an existing
// directory. It returns walked=true when dir itself did not exist and an
// ancestor was selected instead.
func NearestExistingDir(dir string) (existing string, walked bool, err error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false, err
	}
	cur := abs
	for {
		if fi, statErr := os.Stat(cur); statErr == nil && fi.IsDir() {
			return cur, cur != abs, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", true, os.ErrNotExist
		}
		cur = parent
	}
}

// SiblingBadge returns "[pos/total]" for status bar display, or "" if unavailable.
func SiblingBadge(filePath string, showHidden bool) string {
	sibs, idx := Siblings(filePath, showHidden)
	if len(sibs) <= 1 || idx < 0 {
		return ""
	}
	return fmt.Sprintf("[%d/%d]", idx+1, len(sibs))
}

type sortMode uint8

const (
	sortName sortMode = iota
	sortSize
	sortDate
)

func (s sortMode) String() string {
	switch s {
	case sortSize:
		return "size"
	case sortDate:
		return "date"
	default:
		return "name"
	}
}

func sortEntries(entries []Entry, by sortMode) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		switch by {
		case sortSize:
			return entries[i].Size > entries[j].Size
		case sortDate:
			return entries[i].ModTime.After(entries[j].ModTime)
		default:
			if entries[i].lowerName != "" || entries[j].lowerName != "" {
				return entries[i].lowerName < entries[j].lowerName
			}
			return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		}
	})
}

// DirAction indicates why RunDir exited.
type DirAction uint8

const (
	DirQuit DirAction = iota
	DirOpenFile
	DirOpenPlugins
)

// DirResult carries the chosen file path (or active directory and cursor entry for DirOpenPlugins).
type DirResult struct {
	Action   DirAction
	Path     string
	Selected string
}

// RenderCat writes a clean, aligned directory listing for pipe and --cat mode.
func RenderCat(w io.Writer, dir string, entries []Entry, truncated, noColor bool) error {
	bw := bufio.NewWriterSize(w, 32*1024)
	fmt.Fprintf(bw, "%-10s %10s  %-16s  %s\n", "MODE", "SIZE", "MODIFIED", "NAME")
	for i := range entries {
		entries[i].ensureStat()
		e := entries[i]
		name := e.Name
		sizeStr := archive.HumanSize(uint64(max(e.Size, 0)))
		if e.IsDir {
			name += "/"
			sizeStr = "<DIR>"
		}
		if !noColor {
			if col := entryNameColor(e); col != "" {
				name = col + name + term.Reset
			}
		}
		fmt.Fprintf(bw, "%-10s %10s  %-16s  %s\n",
			formatModePOSIX(e.Mode),
			sizeStr,
			e.ModTime.Format("2006-01-02 15:04"),
			name,
		)
	}
	if truncated {
		fmt.Fprintf(bw, "... truncated after %d entries ...\n", len(entries))
	}
	return bw.Flush()
}

// RunDir runs a strictly read-only interactive directory browser starting in dir.
// When rootDir is non-empty and curDir is strictly deeper than rootDir, 'q'/Esc
// steps back to the parent folder instead of quitting the application.
// When selectName is not empty, the cursor starts on the entry with that name.
// metaFn is an optional callback used by the 'i' quick metadata spot popup.
func RunDir(tty *term.TTY, dir, rootDir, selectName string, cfg config.Config, metaFn func(path string) []string) (DirResult, error) {
	curDir, err := filepath.Abs(dir)
	if err != nil {
		return DirResult{}, err
	}
	absRoot := ""
	if rootDir != "" {
		if r, rerr := filepath.Abs(rootDir); rerr == nil {
			absRoot = filepath.Clean(r)
		}
	}
	theme := lang.GetTheme(cfg.Theme)
	iconMode := term.ResolveIconMode(cfg.Icons, cfg.NoColor)
	scr := term.NewScreen(tty.Out())
	showHidden := false
	sortBy := sortName
	var ls term.ListState
	var spotTitle string
	var spotLines []string

	var allEntries []Entry
	var truncated bool
	pendingSelect := ""
	loadDir := func(selectName string) error {
		entries, trunc, err := ListDir(curDir, showHidden)
		if err != nil {
			return err
		}
		allEntries = entries
		truncated = trunc
		ls.Selected, ls.Top = 0, 0
		ls.Filter = ""
		pendingSelect = selectName
		return nil
	}

	if err := loadDir(selectName); err != nil {
		return DirResult{}, err
	}

	applyView := func() []Entry {
		low := strings.ToLower(ls.Filter)
		out := make([]Entry, 0, len(allEntries))
		for i := range allEntries {
			if sortBy == sortSize || sortBy == sortDate {
				allEntries[i].ensureStat()
			}
			e := allEntries[i]
			if low == "" || strings.Contains(e.lowerName, low) {
				out = append(out, e)
			}
		}
		sortEntries(out, sortBy)
		if pendingSelect != "" {
			for i, e := range out {
				if e.Name == pendingSelect {
					ls.Selected = i
					break
				}
			}
			pendingSelect = ""
		}
		return out
	}

	view := applyView()

	render := func() error {
		w, h := tty.Size()
		bodyH := max(h-2, 1)
		ls.Clamp(len(view), bodyH)

		scr.BeginFrame()
		dst := scr.Buf()

		truncTag := ""
		if truncated {
			truncTag = " [truncated]"
		}
		suffix := fmt.Sprintf(" (%d items)%s [sort:%s]", len(view), truncTag, sortBy)
		pathBudget := max(w-len(suffix)-7, 10)
		hdr := fmt.Sprintf(" DIR: %s%s", term.ShortPath(curDir, pathBudget), suffix)
		term.WriteBar(dst, hdr, w, theme.StatusBar, cfg.NoColor)
		dst.WriteString("\r\n")

		if len(view) == 0 {
			emptyMsg := "  (empty directory)"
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
				view[idx].ensureStat()
				e := view[idx]
				name := e.Name
				sizeStr := archive.HumanSize(uint64(max(e.Size, 0)))
				if e.IsDir {
					name += "/"
					sizeStr = "<DIR>"
				}
				isSym := e.Mode&os.ModeSymlink != 0
				icon := term.FileIcon(e.Name, e.IsDir, isSym, iconMode)
				symPlain, symColor := "", ""
				if isSym {
					if target, err := os.Readlink(e.Path); err == nil {
						symPlain = " -> " + target
						if _, statErr := os.Stat(e.Path); statErr != nil {
							symColor = " \x1b[3;38;5;203m-> " + target + " (broken)\x1b[0m"
						} else {
							symColor = " \x1b[3;38;5;244m-> " + target + "\x1b[0m"
						}
					}
				}
				permStr := formatModePOSIX(e.Mode)
				modStr := e.ModTime.Format("2006-01-02 15:04")
				plainBody := fmt.Sprintf("%-10s  %8s  %-16s  %s%s%s",
					permStr, sizeStr, modStr, icon, name, symPlain)
				colorBody := plainBody
				if !cfg.NoColor && idx != ls.Selected {
					permCol := term.ColorPerm(permStr, false)
					nameDisp := term.HighlightSubstring(name, ls.Filter, false)
					cIcon := icon
					if nc := entryNameColor(e); nc != "" {
						cIcon = nc + icon + term.Reset
						nameDisp = nc + nameDisp + term.Reset
					}
					colorBody = fmt.Sprintf("%s  \x1b[38;5;244m%8s  %-16s%s  %s%s%s",
						permCol, sizeStr, modStr, term.Reset, cIcon, nameDisp, symColor)
				}
				ls.WriteRow(dst, w, idx, plainBody, colorBody, cfg.NoColor)
			}
		}

		qLabel := "q:quit"
		if isDescendantDir(curDir, absRoot) {
			qLabel = "q:back"
		}
		footer := " ?:help  Enter/→:open  Home/u/←:parent  i:info  y:copy  /:filter  s:sort  .:hidden  " + qLabel
		if ls.Filtering {
			footer = "/" + ls.Filter + "_"
		} else if ls.StatusMsg != "" {
			footer = " " + ls.StatusMsg
		}
		term.WriteBar(dst, footer, w, theme.StatusBar, cfg.NoColor)
		dst.WriteString(term.ClearEOL)

		if ls.ShowHelp {
			term.RenderOverlay(dst, w, h, "Directory Browser Help", []string{
				"j / k, ↑ / ↓     Move cursor down / up",
				"Enter / →        Open file or enter folder",
				"Home / u / ←     Go to parent folder",
				"i                Quick metadata popup (spot)",
				"y                Copy selected path (OSC 52)",
				"/                Filter entries by name",
				"s                Cycle sort (name, size, date)",
				".                Toggle hidden dotfiles",
				"r                Refresh directory",
				"P                Open Plugins & Mods drawer",
				"g / G            Jump to top / bottom",
				"q / Esc          Quit",
			}, "Press ?, Esc, or q to close", cfg.NoColor)
		} else if len(spotLines) > 0 {
			term.RenderOverlay(dst, w, h, "Info: "+spotTitle, spotLines, "Press i, Esc, or q to close", cfg.NoColor)
		}
		return scr.EndFrame()
	}

	if err := render(); err != nil {
		return DirResult{}, err
	}

	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		var ev term.KeyEvent
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return DirResult{}, err
			}
			continue
		case k, ok := <-keyCh:
			if !ok {
				return DirResult{Action: DirQuit}, nil
			}
			ev = k
		}
		ls.StatusMsg = ""

		if ls.ShowHelp || len(spotLines) > 0 {
			if ev.Kind == term.KeyCtrlC {
				return DirResult{Action: DirQuit}, nil
			}
			ls.ShowHelp = false
			spotLines = nil
			spotTitle = ""
			if err := render(); err != nil {
				return DirResult{}, err
			}
			continue
		}

		if ls.Filtering {
			if ls.HandleFilterKey(ev) {
				view = applyView()
			}
			if err := render(); err != nil {
				return DirResult{}, err
			}
			continue
		}

		refreshDir := func(preserveFilter bool) {
			var curName string
			if ls.Selected >= 0 && ls.Selected < len(view) {
				curName = view[ls.Selected].Name
			}
			entries, trunc, err := ListDir(curDir, showHidden)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					if anc, _, aerr := NearestExistingDir(curDir); aerr == nil {
						curDir = anc
						if lerr := loadDir(""); lerr == nil {
							view = applyView()
							ls.StatusMsg = "folder deleted — moved to " + term.ShortPath(curDir, 40)
							return
						}
					}
				}
				ls.StatusMsg = "refresh failed: " + err.Error()
				return
			}
			allEntries = entries
			truncated = trunc
			if !preserveFilter {
				ls.Filter = ""
			}
			pendingSelect = curName
			view = applyView()
			if ls.Selected >= len(view) {
				ls.Selected = max(len(view)-1, 0)
			}
			ls.StatusMsg = "refreshed"
		}

		goParent := func() {
			parent := filepath.Dir(curDir)
			if parent != curDir {
				childName := filepath.Base(curDir)
				if anc, walked, err := NearestExistingDir(parent); err == nil {
					curDir = anc
					sel := childName
					if walked {
						sel = ""
					}
					if err := loadDir(sel); err != nil {
						ls.StatusMsg = err.Error()
					} else {
						view = applyView()
						if walked {
							ls.StatusMsg = "folder deleted — moved to " + term.ShortPath(curDir, 40)
						}
					}
				} else {
					ls.StatusMsg = err.Error()
				}
			}
		}

		openSelected := func() (DirResult, bool) {
			if ls.Selected < 0 || ls.Selected >= len(view) {
				return DirResult{}, false
			}
			e := view[ls.Selected]
			if e.IsDir {
				prevDir := curDir
				curDir = e.Path
				if err := loadDir(""); err != nil {
					curDir = prevDir
					if errors.Is(err, os.ErrNotExist) {
						refreshDir(true)
						if ls.StatusMsg == "refreshed" {
							ls.StatusMsg = "folder deleted — refreshed"
						}
					} else {
						ls.StatusMsg = err.Error()
					}
				} else {
					view = applyView()
				}
				return DirResult{}, false
			}
			if _, err := os.Stat(e.Path); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					refreshDir(true)
					if ls.StatusMsg == "refreshed" {
						ls.StatusMsg = "file deleted — refreshed"
					}
				} else {
					ls.StatusMsg = err.Error()
				}
				return DirResult{}, false
			}
			return DirResult{Action: DirOpenFile, Path: e.Path}, true
		}

		if ls.HandleNavKey(ev, len(view)) {
			if err := render(); err != nil {
				return DirResult{}, err
			}
			continue
		}

		switch ev.Kind {
		case term.KeyCtrlC:
			return DirResult{Action: DirQuit}, nil
		case term.KeyEsc:
			if isDescendantDir(curDir, absRoot) {
				goParent()
			} else {
				return DirResult{Action: DirQuit}, nil
			}
		case term.KeyLeft, term.KeyBackspace, term.KeyHome:
			goParent()
		case term.KeyRight, term.KeyEnter:
			if res, done := openSelected(); done {
				return res, nil
			}
		case term.KeyRune:
			switch ev.Rune {
			case 'q':
				if isDescendantDir(curDir, absRoot) {
					goParent()
				} else {
					return DirResult{Action: DirQuit}, nil
				}
			case 'y':
				if ls.Selected >= 0 && ls.Selected < len(view) {
					e := view[ls.Selected]
					_ = term.CopyOSC52(tty.Out(), e.Path)
					ls.StatusMsg = "copied path: " + e.Name
				}
			case 'i':
				if ls.Selected >= 0 && ls.Selected < len(view) {
					e := view[ls.Selected]
					if e.IsDir {
						spotTitle = e.Name + "/"
						spotLines = []string{
							"Type:     Directory",
							"Path:     " + term.ShortPath(e.Path, 56),
							"Mode:     " + e.Mode.String(),
							"Modified: " + e.ModTime.Format("2006-01-02 15:04:05"),
						}
					} else if metaFn != nil {
						if lines := metaFn(e.Path); len(lines) > 0 {
							spotTitle = e.Name
							spotLines = lines
						} else {
							ls.StatusMsg = "metadata unavailable for " + e.Name
						}
					}
				}
			case 'u':
				goParent()
			case 's':
				sortBy = (sortBy + 1) % 3
				view = applyView()
			case '.':
				showHidden = !showHidden
				if err := loadDir(""); err == nil {
					view = applyView()
				}
			case 'r':
				refreshDir(true)
			case 'P':
				var sel string
				if ls.Selected >= 0 && ls.Selected < len(view) {
					sel = view[ls.Selected].Name
				}
				return DirResult{Action: DirOpenPlugins, Path: curDir, Selected: sel}, nil
			}
		}
		if err := render(); err != nil {
			return DirResult{}, err
		}
	}
}

// formatModePOSIX formats an os.FileMode as a fixed 10-character POSIX ls -l
// permission string (e.g. "drwxrwxr-t", "lrwxrwxrwx") so sticky/setuid/setgid
// bits never shift columns in the directory browser.
func isDescendantDir(dir, root string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, filepath.Clean(dir))
	if err != nil || rel == "." || rel == "" {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func formatModePOSIX(m os.FileMode) string {
	var buf [10]byte
	switch {
	case m&os.ModeDir != 0:
		buf[0] = 'd'
	case m&os.ModeSymlink != 0:
		buf[0] = 'l'
	case m&os.ModeNamedPipe != 0:
		buf[0] = 'p'
	case m&os.ModeSocket != 0:
		buf[0] = 's'
	case m&os.ModeCharDevice != 0:
		buf[0] = 'c'
	case m&os.ModeDevice != 0:
		buf[0] = 'b'
	default:
		buf[0] = '-'
	}
	const rwx = "rwxrwxrwx"
	perm := m.Perm()
	for i := 0; i < 9; i++ {
		if perm&(1<<uint(8-i)) != 0 {
			buf[i+1] = rwx[i]
		} else {
			buf[i+1] = '-'
		}
	}
	if m&os.ModeSetuid != 0 {
		if buf[3] == 'x' {
			buf[3] = 's'
		} else {
			buf[3] = 'S'
		}
	}
	if m&os.ModeSetgid != 0 {
		if buf[6] == 'x' {
			buf[6] = 's'
		} else {
			buf[6] = 'S'
		}
	}
	if m&os.ModeSticky != 0 {
		if buf[9] == 'x' {
			buf[9] = 't'
		} else {
			buf[9] = 'T'
		}
	}
	return string(buf[:])
}

func entryNameColor(e Entry) string {
	if e.IsDir {
		return "\x1b[1;38;5;81m"
	}
	if e.Mode&os.ModeSymlink != 0 {
		return "\x1b[3;38;5;81m"
	}
	switch term.ClassifyFile(e.Name) {
	case term.CatArchive:
		return "\x1b[38;5;221m"
	case term.CatImage, term.CatBook:
		return "\x1b[38;5;177m"
	case term.CatAudio:
		return "\x1b[38;5;114m"
	}
	return ""
}
