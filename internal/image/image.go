package imageview

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/term"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Protocol identifies the terminal image rendering backend.
type Protocol uint8

const (
	ProtocolHalfBlock Protocol = iota
	ProtocolKitty
)

// SniffFormat checks magic bytes for PNG, JPEG, GIF, or WebP.
func SniffFormat(head []byte) (string, bool) {
	if len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "PNG", true
	}
	if len(head) >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff {
		return "JPEG", true
	}
	if len(head) >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a") {
		return "GIF", true
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return "WebP", true
	}
	return "", false
}

// DetectProtocol picks Kitty Graphics Protocol when supported, else universal TrueColor half-blocks.
func DetectProtocol() Protocol {
	if term.IsModernTerminal() {
		return ProtocolKitty
	}
	return ProtocolHalfBlock
}

// RenderHalfBlock renders img into 24-bit TrueColor Unicode half-block ('▀') lines
// fitting within maxCols x maxRows terminal cells (2 vertical pixels per cell).
func RenderHalfBlock(img image.Image, maxCols, maxRows int) []string {
	if maxCols < 2 || maxRows < 1 {
		return nil
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	targetW := maxCols
	targetH := maxRows * 2 // 2 pixels per cell vertically

	// Preserve aspect ratio
	scaleX := float64(targetW) / float64(srcW)
	scaleY := float64(targetH) / float64(srcH)
	scale := scaleX
	if scaleY < scale {
		scale = scaleY
	}
	if scale > 1.0 {
		scale = 1.0
	}
	dstW := max(int(float64(srcW)*scale), 1)
	dstH := max(int(float64(srcH)*scale), 2)
	if dstH%2 != 0 {
		dstH++
	}

	scaled := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.BiLinear.Scale(scaled, scaled.Bounds(), img, b, draw.Over, nil)

	lines := make([]string, 0, dstH/2)
	var rowBuf bytes.Buffer
	for y := 0; y < dstH; y += 2 {
		rowBuf.Reset()
		for x := 0; x < dstW; x++ {
			top := color.RGBAModel.Convert(scaled.At(x, y)).(color.RGBA)
			bot := color.RGBAModel.Convert(scaled.At(x, y+1)).(color.RGBA)
			fmt.Fprintf(&rowBuf, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", top.R, top.G, top.B, bot.R, bot.G, bot.B)
		}
		rowBuf.WriteString(term.Reset)
		lines = append(lines, rowBuf.String())
	}
	return lines
}

// ScaleMode controls how images and visual PDF pages are sized in the terminal.
type ScaleMode uint8

const (
	ModeFit ScaleMode = iota
	ModeWide
	ModeOrig
)

func (m ScaleMode) String() string {
	switch m {
	case ModeWide:
		return "wide"
	case ModeOrig:
		return "orig"
	default:
		return "fit"
	}
}

// KittyClearSeq deletes all Kitty Graphics Protocol image placements quietly (q=2).
const KittyClearSeq = "\x1b_Ga=d,d=A,q=2\x1b\\"

// WriteFrame renders img into dst using Kitty Graphics Protocol when supported
// (at zoom == 1.0 with color enabled, reusing precomputed kittyB64 when non-empty)
// or TrueColor half-block lines otherwise.
func WriteFrame(dst *bytes.Buffer, img image.Image, kittyB64 string, proto Protocol, w, h, bodyH int, scaleMode ScaleMode, zoom float64, noColor bool) {
	if proto == ProtocolKitty && zoom == 1.0 && !noColor {
		var seq string
		if kittyB64 != "" {
			seq = EncodeKittyBase64(kittyB64, img.Bounds(), w, bodyH, scaleMode)
		} else if s, err := EncodeKittyMode(img, w, bodyH, scaleMode); err == nil {
			seq = s
		}
		if seq != "" {
			dst.WriteString(seq)
		}
		fmt.Fprintf(dst, "\x1b[%d;1H", h)
		return
	}
	maxCols := min(max(int(float64(w)*zoom), 4), w)
	maxRows := min(max(int(float64(bodyH)*zoom), 2), bodyH)
	lines := RenderHalfBlock(img, maxCols, maxRows)
	for i := 0; i < bodyH; i++ {
		if i < len(lines) {
			dst.WriteString(lines[i])
		}
		dst.WriteString(term.ClearEOL + "\r\n")
	}
}

// KittyBase64 returns Base64-encoded PNG bytes for img, reusing rawPNG directly when
// rawPNG already starts with the PNG magic signature.
func KittyBase64(img image.Image, rawPNG []byte) (string, error) {
	if f, ok := SniffFormat(rawPNG); ok && f == "PNG" {
		return base64.StdEncoding.EncodeToString(rawPNG), nil
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pngBuf.Bytes()), nil
}

// EncodeKittyMode encodes img with exact aspect-ratio preservation:
//   - ModeFit: constrains only r= (portrait) or only c= (landscape) so Kitty/Ghostty never stretches.
//   - ModeWide: constrains only c= to fill terminal width proportionally.
//   - ModeOrig: omits both c= and r= for native 1:1 pixel rendering.
func EncodeKittyMode(img image.Image, cols, rows int, mode ScaleMode) (string, error) {
	encoded, err := KittyBase64(img, nil)
	if err != nil {
		return "", err
	}
	return EncodeKittyBase64(encoded, img.Bounds(), cols, rows, mode), nil
}

// EncodeKittyBase64 wraps a precomputed Base64 PNG payload into chunked q=2 Kitty sequences.
func EncodeKittyBase64(encoded string, b image.Rectangle, cols, rows int, mode ScaleMode) string {
	sizeParams := ""
	imgW, imgH := max(b.Dx(), 1), max(b.Dy(), 1)
	switch mode {
	case ModeFit:
		if float64(imgW)/float64(imgH) < float64(cols)/float64(max(rows*2, 1)) {
			sizeParams = fmt.Sprintf("r=%d,", rows)
		} else {
			sizeParams = fmt.Sprintf("c=%d,", cols)
		}
	case ModeWide:
		sizeParams = fmt.Sprintf("c=%d,", cols)
	case ModeOrig:
		sizeParams = ""
	}

	var out bytes.Buffer
	out.Grow(len(encoded) + (len(encoded)/4096+2)*48)
	const chunkSize = 4096
	for i := 0; i < len(encoded); i += chunkSize {
		end := min(i+chunkSize, len(encoded))
		more := 1
		if end == len(encoded) {
			more = 0
		}
		if i == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=T,f=100,q=2,%sm=%d;%s\x1b\\", sizeParams, more, encoded[i:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gq=2,m=%d;%s\x1b\\", more, encoded[i:end])
		}
	}
	return out.String()
}

// MaxImagePixels caps decoded image pixel count (100 MP ≈ 400 MiB RGBA)
// to defend against image decompression bombs.
const MaxImagePixels int64 = 100_000_000

// DecodeSafe checks image dimensions with DecodeConfig before decoding pixels,
// rejecting images whose uncompressed RGBA footprint exceeds MaxImagePixels.
func DecodeSafe(data []byte) (image.Image, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, "", fmt.Errorf("invalid image dimensions %dx%d", cfg.Width, cfg.Height)
	}
	if int64(cfg.Width) > MaxImagePixels/int64(cfg.Height) {
		return nil, "", fmt.Errorf("image too large (%dx%d exceeds %d megapixel limit)",
			cfg.Width, cfg.Height, MaxImagePixels/1_000_000)
	}
	return image.Decode(bytes.NewReader(data))
}

// ExtraKey configures an opt-in shortcut contributed by an enabled plugin to RunViewer.
// OnPress handles imperative actions or nested views; ToggleOverlay toggles an in-memory
// annotated image layer (such as picgrep OCR bounding boxes) on any RunViewer surface.
type ExtraKey struct {
	Key           rune
	Hint          string
	HelpLine      string
	BusyMsg       string
	OnPress       func(tty *term.TTY) (act nav.BrowseAction, exit bool, statusMsg string, err error)
	ToggleOverlay func(base image.Image) (annotated image.Image, badge string, statusMsg string, err error)
}

// ViewerSpec configures the shared Kitty/half-block visual viewer loop used by
// standalone images, EPUB covers, and visual PDF pages.
type ViewerSpec struct {
	Path           string
	HelpTitle      string
	HelpLines      []string
	ExtraKeys      []ExtraKey
	UpIsParent     bool
	MultiFile      bool
	InitialErr     nav.BrowseAction
	PrepareFrame   func() error
	BaseImage      func() (img image.Image, kittyB64 string)
	OnOverlayShown func()
	RenderBody     func(dst *bytes.Buffer, dispImg image.Image, dispKittyB64, overlayBadge, extraHints string, proto Protocol, w, h, bodyH int, scale ScaleMode) string
	OnKey          func(ev term.KeyEvent, scale *ScaleMode) (act nav.BrowseAction, exit bool)
}

// RunViewer executes the shared Kitty/half-block TUI controller with automatic Kitty placement
// cleanup, reused frame buffer, help modal, 'z' scale cycling, 'y' OSC 52 path copy, overlays, and browse keys.
func RunViewer(tty *term.TTY, cfg config.Config, spec ViewerSpec) (nav.BrowseAction, error) {
	theme := lang.GetTheme(cfg.Theme)
	proto := DetectProtocol()
	scr := term.NewScreen(tty.Out())
	showHelp := false
	statusMsg := ""
	scaleMode := ModeFit

	helpLines := make([]string, 0, len(spec.HelpLines)+len(spec.ExtraKeys)+3)
	helpLines = append(helpLines, spec.HelpLines...)
	var extraHints string
	for _, ek := range spec.ExtraKeys {
		if ek.HelpLine != "" {
			helpLines = append(helpLines, ek.HelpLine)
		}
		if ek.Hint != "" {
			extraHints += "  " + ek.Hint
		}
	}
	if spec.MultiFile {
		helpLines = append(helpLines, "{ / }            Prev / next CLI file")
	}
	helpLines = append(helpLines, "P                Open Plugins & Mods drawer")
	helpLines = append(helpLines, "q / Esc          Quit")

	var overlayBase image.Image
	var overlayImg image.Image
	var overlayKittyB64 string
	var overlayBadge string
	var overlayMsg string
	var overlayKey rune
	showOverlay := false

	if proto == ProtocolKitty && !cfg.NoColor {
		defer func() {
			_, _ = tty.Out().Write([]byte(KittyClearSeq))
		}()
	}

	syncBaseImage := func() (image.Image, string) {
		if spec.BaseImage == nil {
			return nil, ""
		}
		baseImg, baseB64 := spec.BaseImage()
		if baseImg != overlayBase {
			overlayBase = baseImg
			overlayImg = nil
			overlayKittyB64 = ""
			overlayBadge = ""
			overlayMsg = ""
			overlayKey = 0
			showOverlay = false
		}
		return baseImg, baseB64
	}

	render := func() error {
		if spec.PrepareFrame != nil {
			if err := spec.PrepareFrame(); err != nil {
				return err
			}
		}
		baseImg, baseB64 := syncBaseImage()
		dispImg := baseImg
		dispB64 := baseB64
		activeBadge := ""
		if showOverlay && overlayImg != nil {
			dispImg = overlayImg
			dispB64 = overlayKittyB64
			if overlayBadge != "" {
				activeBadge = " [" + overlayBadge + "]"
			}
		}

		w, h := tty.Size()
		bodyH := max(h-1, 1)
		scr.BeginFrame()
		dst := scr.Buf()
		if proto == ProtocolKitty && !cfg.NoColor {
			dst.WriteString(KittyClearSeq)
		}
		dst.WriteString(term.ClearScreen)

		var defaultStatus string
		if showHelp {
			for i := 0; i < bodyH; i++ {
				dst.WriteString(term.ClearEOL + "\r\n")
			}
			defaultStatus = " " + filepath.Base(spec.Path)
		} else {
			defaultStatus = spec.RenderBody(dst, dispImg, dispB64, activeBadge, extraHints, proto, w, h, bodyH, scaleMode)
		}

		status := defaultStatus
		if statusMsg != "" {
			status = " " + statusMsg
		}
		term.WriteBar(dst, status, w, theme.StatusBar, cfg.NoColor)
		if showHelp {
			term.RenderOverlay(dst, w, h, spec.HelpTitle, helpLines, "Press ?, Esc, or q to close", cfg.NoColor)
		}
		return scr.EndFrame()
	}

	if err := render(); err != nil {
		return spec.InitialErr, err
	}
	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		case ev, ok := <-keyCh:
			if !ok {
				return nav.BrowseQuit, nil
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
			if act, ok := nav.MatchBrowseKey(ev, cfg.Browse, spec.MultiFile, spec.UpIsParent); ok {
				return act, nil
			}
			handledExtra := false
			if ev.Kind == term.KeyRune {
				for _, ek := range spec.ExtraKeys {
					if ek.Key != ev.Rune {
						continue
					}
					if ek.ToggleOverlay != nil && spec.BaseImage != nil {
						baseImg, _ := syncBaseImage()
						if showOverlay && overlayKey == ek.Key {
							showOverlay = false
							statusMsg = "overlay hidden"
						} else if baseImg != nil {
							if overlayImg == nil || overlayKey != ek.Key {
								if ek.BusyMsg != "" {
									term.FlashStatus(tty, ek.BusyMsg, theme.StatusBar, cfg.NoColor)
								}
								ann, badge, msg, err := ek.ToggleOverlay(baseImg)
								if err != nil {
									statusMsg = "error: " + err.Error()
									handledExtra = true
									break
								}
								overlayImg = ann
								overlayBadge = badge
								overlayMsg = msg
								overlayKey = ek.Key
								overlayKittyB64 = ""
								if proto == ProtocolKitty && !cfg.NoColor && ann != nil {
									overlayKittyB64, _ = KittyBase64(ann, nil)
								}
							}
							if spec.OnOverlayShown != nil {
								spec.OnOverlayShown()
							}
							showOverlay = overlayImg != nil
							statusMsg = overlayMsg
						}
						handledExtra = true
						break
					}
					if ek.OnPress != nil {
						if ek.BusyMsg != "" {
							term.FlashStatus(tty, ek.BusyMsg, theme.StatusBar, cfg.NoColor)
						}
						act, exit, msg, err := ek.OnPress(tty)
						if err != nil {
							statusMsg = "error: " + err.Error()
						} else if msg != "" {
							statusMsg = msg
						}
						if exit {
							return act, nil
						}
						handledExtra = true
						break
					}
				}
				if !handledExtra {
					switch ev.Rune {
					case '?':
						showHelp = true
					case 'y':
						_ = term.CopyOSC52(tty.Out(), spec.Path)
						statusMsg = "copied path: " + filepath.Base(spec.Path)
					case 'z':
						scaleMode = (scaleMode + 1) % 3
					}
				}
			}
			if !handledExtra && spec.OnKey != nil {
				if act, exit := spec.OnKey(ev, &scaleMode); exit {
					return act, nil
				}
			}
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		}
	}
}

// Run displays an image interactively with fit-to-window, zoom (+/-), lazy metadata toggle (m/i),
// and optional plugin-contributed ExtraKeys. loadMeta is called at most once on first 'm'/'i' toggle.
func Run(tty *term.TTY, name string, data []byte, loadMeta func() []string, cfg config.Config, multiFile bool, extraKeys []ExtraKey) (nav.BrowseAction, error) {
	img, format, err := DecodeSafe(data)
	if err != nil {
		return nav.BrowseQuit, fmt.Errorf("decode image: %w", err)
	}
	var kittyB64 string
	if DetectProtocol() == ProtocolKitty && !cfg.NoColor {
		kittyB64, _ = KittyBase64(img, data)
	}
	showMeta := false
	metaLoaded := false
	var metaLines []string
	zoom := 1.0
	b := img.Bounds()

	return RunViewer(tty, cfg, ViewerSpec{
		Path:      name,
		HelpTitle: "Image Viewer Help",
		HelpLines: []string{
			"z                Cycle scale mode (fit, wide, orig)",
			"+ / -            Zoom in / out (half-block mode)",
			"m / i            Toggle EXIF and image metadata",
			"y                Copy file path (OSC 52)",
			"← / →            Prev / next sibling (Browse Mode)",
			"Home / u         Parent folder (Browse Mode)",
		},
		ExtraKeys:  extraKeys,
		UpIsParent: true,
		MultiFile:  multiFile,
		InitialErr: nav.BrowseQuit,
		BaseImage: func() (image.Image, string) {
			return img, kittyB64
		},
		OnOverlayShown: func() {
			showMeta = false
		},
		RenderBody: func(dst *bytes.Buffer, dispImg image.Image, dispB64, overlayBadge, extraHints string, proto Protocol, w, h, bodyH int, scaleMode ScaleMode) string {
			if showMeta {
				for i := 0; i < bodyH && i < len(metaLines); i++ {
					cut, _ := term.SliceCols(metaLines[i], 0, w)
					dst.WriteString(cut)
					dst.WriteString(term.ClearEOL + "\r\n")
				}
				for i := len(metaLines); i < bodyH; i++ {
					dst.WriteString(term.ClearEOL + "\r\n")
				}
			} else {
				WriteFrame(dst, dispImg, dispB64, proto, w, h, bodyH, scaleMode, zoom, cfg.NoColor)
			}
			hints := "?:help  z:size  m:meta  y:copy" + extraHints + "  +/-:zoom  q:quit"
			if cfg.Browse {
				hints = "?:help  ◀/▶:sibling  Home/u:dir  z:size  m:meta  y:copy" + extraHints + "  q:quit"
			}
			if multiFile {
				hints = "{/}:file  " + hints
			}
			return fmt.Sprintf(" %s (%s %dx%d) [%s]%s │ %s",
				filepath.Base(name), strings.ToUpper(format), b.Dx(), b.Dy(), scaleMode, overlayBadge, hints)
		},
		OnKey: func(ev term.KeyEvent, _ *ScaleMode) (nav.BrowseAction, bool) {
			if ev.Kind == term.KeyRune {
				switch ev.Rune {
				case 'm', 'i':
					showMeta = !showMeta
					if showMeta && !metaLoaded {
						metaLoaded = true
						if loadMeta != nil {
							metaLines = loadMeta()
						}
					}
				case 'z':
					zoom = 1.0
				case '+', '=':
					if zoom < 1.0 {
						zoom = min(zoom+0.15, 1.0)
					}
				case '-':
					zoom = max(zoom-0.15, 0.25)
				}
			}
			return nav.BrowseQuit, false
		},
	})
}
