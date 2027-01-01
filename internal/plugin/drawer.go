package plugin

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

type drawerRow struct {
	header     bool
	label      string
	pluginID   string
	title      string
	enabled    bool
	status     string
	configHint string
}

// buildDrawerRows constructs grouped display rows and selectable plugin row indices,
// preserving group registration order (matching PapyrWM's buildDrawerRows).
func buildDrawerRows(infos []PluginInfo) ([]drawerRow, []int) {
	if len(infos) == 0 {
		return nil, nil
	}
	var groups []string
	byGroup := make(map[string][]PluginInfo)
	for _, info := range infos {
		g := info.Group
		if g == "" {
			g = "Plugins"
		}
		if _, seen := byGroup[g]; !seen {
			groups = append(groups, g)
		}
		byGroup[g] = append(byGroup[g], info)
	}

	var rows []drawerRow
	var selectable []int
	for _, g := range groups {
		rows = append(rows, drawerRow{
			header: true,
			label:  g,
		})
		for _, info := range byGroup[g] {
			selectable = append(selectable, len(rows))
			rows = append(rows, drawerRow{
				pluginID:   info.ID,
				title:      info.Title,
				label:      fmt.Sprintf("%s (%s)", info.Title, info.ID),
				enabled:    info.Enabled,
				status:     info.Status,
				configHint: info.ConfigHint,
			})
		}
	}
	return rows, selectable
}

// RenderDrawerFrame renders one deterministic 80x24-compatible Plugins & Mods drawer frame.
func RenderDrawerFrame(scr *term.Screen, w, h int, rows []drawerRow, selectable []int, selPos, top int, cfgPath, statusMsg string, showHelp bool, cfg config.Config) error {
	if w < 10 {
		w = 80
	}
	if h < 4 {
		h = 24
	}
	theme := lang.GetTheme(cfg.Theme)
	bodyH := max(h-2, 1)

	scr.BeginFrame()
	dst := scr.Buf()
	dst.WriteString(term.ClearScreen)

	enabledCount := 0
	for _, idx := range selectable {
		if rows[idx].enabled {
			enabledCount++
		}
	}
	cfgBadge := "session-only"
	if cfgPath != "" {
		cfgBadge = term.ShortPath(cfgPath, max(w-40, 18))
	}
	hdr := fmt.Sprintf(" FileLens Plugins & Mods (%d/%d enabled) │ %s", enabledCount, len(selectable), cfgBadge)
	term.WriteBar(dst, hdr, w, theme.StatusBar, cfg.NoColor)
	dst.WriteString("\r\n")

	selRow := -1
	if selPos >= 0 && selPos < len(selectable) {
		selRow = selectable[selPos]
	}

	for r := 0; r < bodyH; r++ {
		idx := top + r
		if idx >= len(rows) {
			dst.WriteString(term.ClearEOL + "\r\n")
			continue
		}
		row := rows[idx]
		if row.header {
			plain := " ── " + row.label + " ──"
			cut, _ := term.SliceCols(plain, 0, w)
			if !cfg.NoColor {
				dst.WriteString("\x1b[1;38;5;214m")
				dst.WriteString(cut)
				dst.WriteString(term.Reset)
			} else {
				dst.WriteString(cut)
			}
			dst.WriteString(term.ClearEOL + "\r\n")
			continue
		}

		isSelected := idx == selRow
		checkPlain := "[ ]"
		checkColor := "\x1b[38;5;242m[ ]\x1b[0m"
		if row.enabled {
			checkPlain = "[x]"
			checkColor = "\x1b[1;38;5;78m[x]\x1b[0m"
		}
		badgePlain := ""
		badgeColor := ""
		if row.status != "" {
			badgePlain = " [" + row.status + "]"
			badgeColor = " \x1b[38;5;110m[" + row.status + "]\x1b[0m"
		}

		if isSelected {
			line := fmt.Sprintf(" > %s %-13s %s%s", checkPlain, row.pluginID, row.title, badgePlain)
			if !cfg.NoColor {
				dst.WriteString(term.ReverseOn)
			}
			cut, used := term.SliceCols(line, 0, w)
			dst.WriteString(cut)
			if used < w {
				dst.WriteString(strings.Repeat(" ", w-used))
			}
			if !cfg.NoColor {
				dst.WriteString(term.Reset)
			}
		} else if cfg.NoColor {
			line := fmt.Sprintf("   %s %-13s %s%s", checkPlain, row.pluginID, row.title, badgePlain)
			cut, _ := term.SliceCols(line, 0, w)
			dst.WriteString(cut)
		} else {
			prefix := fmt.Sprintf("   %s \x1b[38;5;81m%-13s\x1b[0m %s%s", checkColor, row.pluginID, row.title, badgeColor)
			plain := fmt.Sprintf("   %s %-13s %s%s", checkPlain, row.pluginID, row.title, badgePlain)
			if term.DisplayWidth(plain) <= w {
				dst.WriteString(prefix)
			} else {
				cut, _ := term.SliceCols(plain, 0, w)
				dst.WriteString(cut)
			}
		}
		dst.WriteString(term.ClearEOL + "\r\n")
	}

	footer := " Space:toggle & save  j/k:move  y:copy env  ?:help  P/Enter/Esc:close"
	if statusMsg != "" {
		footer = " " + statusMsg
	} else if selRow >= 0 && selRow < len(rows) && rows[selRow].configHint != "" {
		footer = " " + rows[selRow].configHint + " │ Space:toggle  y:env  ?:help  P:close"
	}
	term.WriteBar(dst, footer, w, theme.StatusBar, cfg.NoColor)
	dst.WriteString(term.ClearEOL)

	if showHelp {
		term.RenderOverlay(dst, w, h, "Plugins & Mods Help", []string{
			"j / k, ↑ / ↓     Select plugin across groups",
			"Space            Enable / disable plugin & save config.json",
			"g / G            First / last plugin",
			"y                Copy FILELENS_PLUGINS=... override (OSC 52)",
			"P / Enter / Esc  Close drawer and preserve current view",
		}, "Press ?, Esc, or q to close", cfg.NoColor)
	}
	return scr.EndFrame()
}

// RunDrawer opens the interactive 'P' Plugins & Mods drawer over tty, allowing live
// plugin toggling with atomic persistence to host.ConfigPath() (~/.config/filelens/config.json).
func RunDrawer(tty *term.TTY, host *Host, cfg config.Config) error {
	if host == nil {
		return nil
	}
	cfgPath := host.ConfigPath()
	scr := term.NewScreen(tty.Out())
	var rows []drawerRow
	var selectable []int
	selPos := 0
	top := 0
	showHelp := false
	statusMsg := ""

	keepVisible := func(bodyH int) {
		if len(selectable) == 0 {
			top = 0
			return
		}
		rowIdx := selectable[selPos]
		// Include preceding group header when scrolling upward to the first item in a group.
		targetTop := rowIdx
		if rowIdx > 0 && rows[rowIdx-1].header {
			targetTop = rowIdx - 1
		}
		if targetTop < top {
			top = targetTop
		}
		if rowIdx >= top+bodyH {
			top = rowIdx - bodyH + 1
		}
		maxTop := max(len(rows)-bodyH, 0)
		if top > maxTop {
			top = maxTop
		}
		if top < 0 {
			top = 0
		}
	}

	syncRows := func(preserveID string) {
		rows, selectable = buildDrawerRows(host.Infos())
		if len(selectable) == 0 {
			selPos, top = 0, 0
			return
		}
		if preserveID != "" {
			for i, rIdx := range selectable {
				if rows[rIdx].pluginID == preserveID {
					selPos = i
					break
				}
			}
		}
		selPos = max(0, min(selPos, len(selectable)-1))
	}
	syncRows("")

	render := func() error {
		w, h := tty.Size()
		keepVisible(max(h-2, 1))
		return RenderDrawerFrame(scr, w, h, rows, selectable, selPos, top, cfgPath, statusMsg, showHelp, cfg)
	}

	if err := render(); err != nil {
		return err
	}

	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return err
			}
		case ev, ok := <-keyCh:
			if !ok {
				return nil
			}
			statusMsg = ""
			if showHelp {
				if ev.Kind == term.KeyCtrlC {
					return nil
				}
				showHelp = false
				if err := render(); err != nil {
					return err
				}
				continue
			}

			switch ev.Kind {
			case term.KeyCtrlC, term.KeyEsc, term.KeyEnter:
				return nil
			case term.KeyUp, term.KeyMouseWheelUp:
				if selPos > 0 {
					selPos--
				}
			case term.KeyDown, term.KeyMouseWheelDown:
				if selPos < len(selectable)-1 {
					selPos++
				}
			case term.KeyHome:
				selPos = 0
			case term.KeyEnd:
				selPos = max(len(selectable)-1, 0)
			case term.KeyRune:
				switch ev.Rune {
				case 'P', 'q':
					return nil
				case '?':
					showHelp = true
				case 'j':
					if selPos < len(selectable)-1 {
						selPos++
					}
				case 'k':
					if selPos > 0 {
						selPos--
					}
				case 'g':
					selPos = 0
				case 'G':
					selPos = max(len(selectable)-1, 0)
				case 'y':
					spec := host.ExportEnvSpec()
					var outBuf bytes.Buffer
					_ = term.CopyOSC52(&outBuf, spec)
					_, _ = tty.Out().Write(outBuf.Bytes())
					statusMsg = "copied: " + spec
				case ' ':
					if selPos >= 0 && selPos < len(selectable) {
						id := rows[selectable[selPos]].pluginID
						info, err := host.Toggle(id, cfgPath)
						if err != nil {
							statusMsg = "error: " + err.Error()
						} else {
							syncRows(id)
							stateWord := "disabled"
							if info.Enabled {
								stateWord = "enabled"
							}
							if cfgPath != "" {
								statusMsg = fmt.Sprintf("%s %s (saved to %s)", info.ID, stateWord, term.ShortPath(cfgPath, 42))
							} else {
								statusMsg = fmt.Sprintf("%s %s (session)", info.ID, stateWord)
							}
						}
					}
				}
			}
			if err := render(); err != nil {
				return err
			}
		}
	}
}
