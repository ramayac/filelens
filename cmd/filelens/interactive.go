package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/fsnav"
	"github.com/ramayac/filelens/internal/hex"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	"github.com/ramayac/filelens/internal/plugin"
	"github.com/ramayac/filelens/internal/plugin/builtins"
	"github.com/ramayac/filelens/internal/term"
)

// runInteractive runs a single flat, non-recursive navigation loop across all file types,
// CLI file arguments, and the 'P' Plugins & Mods drawer, backed by nav.History and plugin.Host.
func runInteractive(tty *term.TTY, files []string, cfg config.Config, reg *lang.Registry, host *plugin.Host, cfgPath string) error {
	var history nav.History
	fileIdx := 0
	curPath := files[0]
	startLine := 0
	anchor := ""
	statusMsg := ""
	multiFile := len(files) > 1

	popOrExit := func(cur string, line int) bool {
		if prev, ok := history.Back(nav.Frame{Path: cur, TopLine: line}); ok {
			curPath, startLine, anchor = prev.Path, prev.TopLine, ""
			return true
		}
		return false
	}

	stepCLIFile := func(delta int) bool {
		if !multiFile {
			return false
		}
		fileIdx = (fileIdx + delta + len(files)) % len(files)
		curPath, startLine, anchor = files[fileIdx], 0, ""
		return true
	}

	applyBrowse := func(act nav.BrowseAction) bool {
		switch act {
		case nav.BrowsePrevFile:
			return stepCLIFile(-1)
		case nav.BrowseNextFile:
			return stepCLIFile(+1)
		default:
			return handleBrowseAction(&curPath, &startLine, &anchor, act)
		}
	}

	finishBrowse := func(act nav.BrowseAction, keepTop int) bool {
		if act == nav.BrowseOpenPlugins {
			startLine = keepTop
			_, _ = plugin.RunDrawer(tty, host, cfgPath, cfg)
			return true
		}
		return applyBrowse(act) || popOrExit(curPath, keepTop)
	}

	prevPath := ""
	for {
		debugLog(cfg, "opening %s (line=%d anchor=%q browse=%v)", curPath, startLine, anchor, cfg.Browse)
		lastPath := prevPath
		prevPath = curPath

		// 0. Directory target -> read-only directory browser (auto-enables Browse Mode)
		if fi, err := os.Stat(curPath); err == nil && fi.IsDir() {
			cfg.Browse = true
			dRes, err := fsnav.RunDir(tty, curPath, dirCursorName(curPath, lastPath), cfg, func(p string) []string {
				return extractMetaLines(p, nil, reg, host)
			})
			if err != nil {
				return err
			}
			switch dRes.Action {
			case fsnav.DirOpenFile:
				curPath, startLine, anchor = dRes.Path, 0, ""
				continue
			case fsnav.DirOpenPlugins:
				curPath, startLine, anchor = dRes.Path, 0, ""
				if dRes.Selected != "" {
					prevPath = filepath.Join(dRes.Path, dRes.Selected)
				}
				_, _ = plugin.RunDrawer(tty, host, cfgPath, cfg)
				continue
			default:
				return nil
			}
		}

		head, fi, err := buffer.ReadHead(curPath, 8192)
		if err != nil {
			return err
		}

		var sibBadge, fileBadge string
		if cfg.Browse {
			sibBadge = fsnav.SiblingBadge(curPath, false)
		}
		if multiFile && curPath == files[fileIdx] {
			fileBadge = fmt.Sprintf("(%d/%d)", fileIdx+1, len(files))
		}

		env := plugin.InspectEnv{
			Cfg:           cfg,
			Reg:           reg,
			Host:          host,
			MultiFile:     multiFile,
			CanBack:       history.CanBack(),
			CanForward:    history.CanForward(),
			StartLine:     startLine,
			Anchor:        anchor,
			SiblingBadge:  sibBadge,
			FileBadge:     fileBadge,
			InitialStatus: statusMsg,
			ViewNested: func(t *term.TTY, entryName string, entryData []byte) error {
				return viewInMemory(t, entryName, entryData, cfg, reg, host, cfgPath)
			},
		}
		anchor = ""
		statusMsg = ""

		target := plugin.Target{
			Name:     curPath,
			DiskPath: curPath,
			Head:     head,
			Size:     fi.Size(),
			Regular:  fi.Mode().IsRegular(),
		}

		// 1. Enabled Format Inspector plugins (EPUB, Archive, Audio, Image, PDF, Torrent)
		iRes, err := host.InspectInteractive(tty, target, env)
		if err != nil {
			return err
		}
		var pagerRes pager.Result
		var docMeta any
		if iRes.Handled && !iRes.UsedPager {
			if finishBrowse(iRes.BrowseAct, 0) {
				continue
			}
			return nil
		} else if iRes.Handled && iRes.UsedPager {
			pagerRes = iRes.PagerRes
			docMeta = iRes.DocMeta
		} else {
			// 2. Fallback: Text, Code, Gzip, or Binary (hex dump)
			origBuf, err := buffer.OpenFile(curPath)
			if err != nil {
				return err
			}
			viewBuf, language := prepareTextOrHex(curPath, origBuf, reg)
			res, _, err := builtins.RunPager(tty, viewBuf, language, curPath, nil, env)
			_ = origBuf.Close()
			if err != nil {
				return err
			}
			pagerRes = res
		}

		switch pagerRes.Action {
		case pager.ActionFollowLink:
			resolved, status := nav.Resolve(curPath, pagerRes.Link)
			switch status {
			case nav.ResolveOK:
				history.Push(nav.Frame{Path: curPath, TopLine: pagerRes.TopLine})
				curPath, startLine, anchor = resolved.Path, 0, resolved.Anchor
			case nav.ResolveBlockedNonMD:
				if err := term.CopyOSC52(tty.Out(), pagerRes.Link.Target); err != nil {
					statusMsg = "copy failed: " + err.Error()
				} else {
					statusMsg = "copied non-md link: " + pagerRes.Link.Target
				}
				startLine = pagerRes.TopLine
			case nav.ResolveBlockedSymlink:
				debugLog(cfg, "blocked symlink link %q from %s", pagerRes.Link.Target, curPath)
				statusMsg = "link blocked (non-md symlink): " + pagerRes.Link.Target
				startLine = pagerRes.TopLine
			case nav.ResolveNotFound:
				debugLog(cfg, "unresolved link %q from %s", pagerRes.Link.Target, curPath)
				statusMsg = "link not found: " + pagerRes.Link.Target
				startLine = pagerRes.TopLine
			default:
				debugLog(cfg, "blocked link %q from %s", pagerRes.Link.Target, curPath)
				statusMsg = "cannot open link: " + pagerRes.Link.Target
				startLine = pagerRes.TopLine
			}
		case pager.ActionBack:
			if !popOrExit(curPath, pagerRes.TopLine) {
				return nil
			}
		case pager.ActionForward:
			if next, ok := history.Forward(nav.Frame{Path: curPath, TopLine: pagerRes.TopLine}); ok {
				curPath, startLine, anchor = next.Path, next.TopLine, ""
			} else {
				startLine = pagerRes.TopLine
			}
		case pager.ActionNextFile:
			stepCLIFile(+1)
		case pager.ActionPrevFile:
			stepCLIFile(-1)
		case pager.ActionPrevSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowsePrevSibling)
		case pager.ActionNextSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseNextSibling)
		case pager.ActionOpenParentDir:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseParentDir)
		case pager.ActionOpenPlugins:
			startLine = pagerRes.TopLine
			_, _ = plugin.RunDrawer(tty, host, cfgPath, cfg)
		case pager.ActionPluginKey:
			startLine = pagerRes.TopLine
			oc, err := runPagerPluginAction(tty, host, reg, curPath, curPath, docMeta, pagerRes.PluginKey, cfg, multiFile)
			if err != nil {
				statusMsg = "plugin error: " + err.Error()
			} else if oc.StatusMsg != "" {
				statusMsg = oc.StatusMsg
			}
			if oc.ExitViewer {
				if !finishBrowse(oc.BrowseAct, pagerRes.TopLine) {
					return nil
				}
			}
		default:
			return nil
		}
	}
}

func runPagerPluginAction(tty *term.TTY, host *plugin.Host, reg *lang.Registry, name, diskPath string, docMeta any, key rune, cfg config.Config, multiFile bool) (plugin.ActionOutcome, error) {
	if host == nil {
		return plugin.ActionOutcome{}, nil
	}
	actions := host.ViewerActions(plugin.ViewerContext{
		Kind:     plugin.ViewerPager,
		Name:     name,
		DiskPath: diskPath,
		Meta:     docMeta,
		Host:     host,
		Reg:      reg,
	})
	for _, as := range actions {
		if as.Key == key && as.Run != nil {
			return as.Run(tty, cfg, multiFile)
		}
	}
	return plugin.ActionOutcome{}, nil
}

func extractMetaLines(path string, raw []byte, reg *lang.Registry, host *plugin.Host) []string {
	var opts meta.ExtractOptions
	if host != nil {
		opts = host.MetaExtractOptions()
	}
	if mi, err := meta.ExtractWithOptions(path, raw, reg, opts); err == nil {
		return meta.FormatLines(mi)
	}
	return nil
}

func handleBrowseAction(curPath *string, startLine *int, anchor *string, act nav.BrowseAction) bool {
	switch act {
	case nav.BrowsePrevSibling, nav.BrowseNextSibling:
		delta := +1
		if act == nav.BrowsePrevSibling {
			delta = -1
		}
		if next, _, _, ok := fsnav.StepSibling(*curPath, delta, false); ok {
			*curPath, *startLine, *anchor = next, 0, ""
			return true
		}
	case nav.BrowseParentDir:
		if abs, err := filepath.Abs(*curPath); err == nil {
			target := filepath.Dir(abs)
			if anc, _, aerr := fsnav.NearestExistingDir(target); aerr == nil {
				target = anc
			}
			*curPath, *startLine, *anchor = target, 0, ""
			return true
		}
	}
	return false
}

// dirCursorName returns the base name of lastPath when lastPath is a direct
// child of dir, so the directory browser keeps the cursor on the last viewed file.
func dirCursorName(dir, lastPath string) string {
	if lastPath == "" {
		return ""
	}
	absDir, err1 := filepath.Abs(dir)
	absLast, err2 := filepath.Abs(lastPath)
	if err1 != nil || err2 != nil || filepath.Dir(absLast) != absDir {
		return ""
	}
	return filepath.Base(absLast)
}

func viewInMemory(tty *term.TTY, name string, data []byte, cfg config.Config, reg *lang.Registry, host *plugin.Host, cfgPath string) error {
	cfgNested := cfg
	cfgNested.Browse = false
	topLine := 0
	for {
		env := plugin.InspectEnv{
			Cfg:       cfgNested,
			Reg:       reg,
			Host:      host,
			CanBack:   true,
			StartLine: topLine,
			ViewNested: func(t *term.TTY, n string, d []byte) error {
				return viewInMemory(t, n, d, cfgNested, reg, host, cfgPath)
			},
		}
		target := plugin.Target{
			Name: name,
			Head: data,
			Data: data,
			Size: int64(len(data)),
		}
		iRes, err := host.InspectInteractive(tty, target, env)
		if err != nil {
			return err
		}
		if iRes.Handled && !iRes.UsedPager {
			if iRes.BrowseAct == nav.BrowseOpenPlugins {
				_, _ = plugin.RunDrawer(tty, host, cfgPath, cfgNested)
				continue
			}
			return nil
		}
		var res pager.Result
		var docMeta any
		if iRes.Handled && iRes.UsedPager {
			res = iRes.PagerRes
			docMeta = iRes.DocMeta
		} else {
			buf, language := prepareTextOrHex(name, buffer.FromBytes(name, data), reg)
			res, _, err = builtins.RunPager(tty, buf, language, "", nil, env)
			if err != nil {
				return err
			}
		}
		switch res.Action {
		case pager.ActionOpenPlugins:
			topLine = res.TopLine
			_, _ = plugin.RunDrawer(tty, host, cfgPath, cfgNested)
			continue
		case pager.ActionPluginKey:
			topLine = res.TopLine
			oc, _ := runPagerPluginAction(tty, host, reg, name, "", docMeta, res.PluginKey, cfgNested, false)
			if oc.ExitViewer && oc.BrowseAct == nav.BrowseOpenPlugins {
				_, _ = plugin.RunDrawer(tty, host, cfgPath, cfgNested)
			}
			continue
		}
		return nil
	}
}

func prepareTextOrHex(name string, buf *buffer.Buffer, reg *lang.Registry) (*buffer.Buffer, lang.Language) {
	if buf.IsBinary() {
		return buffer.FromBytes(name+" [hex]", hex.Dump(buf.Bytes())), lang.Plain{}
	}
	var firstLine []byte
	if buf.LineCount() > 0 {
		firstLine = buf.Line(0)
	}
	return buf, reg.Detect(name, firstLine)
}
