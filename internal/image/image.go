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
	"os"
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
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return ProtocolKitty
	}
	t := os.Getenv("TERM")
	tp := os.Getenv("TERM_PROGRAM")
	if t == "xterm-kitty" || t == "xterm-ghostty" || tp == "WezTerm" || tp == "ghostty" {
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

// EncodeKitty encodes img in default ModeFit using Kitty Graphics Protocol (q=2 quiet mode).
func EncodeKitty(img image.Image, cols, rows int) (string, error) {
	return EncodeKittyMode(img, cols, rows, ModeFit)
}

// EncodeKittyMode encodes img with exact aspect-ratio preservation:
//   - ModeFit: constrains only r= (portrait) or only c= (landscape) so Kitty/Ghostty never stretches.
//   - ModeWide: constrains only c= to fill terminal width proportionally.
//   - ModeOrig: omits both c= and r= for native 1:1 pixel rendering.
func EncodeKittyMode(img image.Image, cols, rows int, mode ScaleMode) (string, error) {
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return "", err
	}
	encoded := base64.StdEncoding.EncodeToString(pngBuf.Bytes())

	sizeParams := ""
	b := img.Bounds()
	imgW, imgH := max(b.Dx(), 1), max(b.Dy(), 1)
	switch mode {
	case ModeFit:
		// Terminal cells are ~2x taller than wide (cols vs rows*2 in pixel-equivalent units).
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
	return out.String(), nil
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

// Run displays an image interactively with fit-to-window, zoom (+/-), and metadata toggle (m/i).
func Run(tty *term.TTY, name string, data []byte, metaLines []string, cfg config.Config) (nav.BrowseAction, error) {
	img, format, err := DecodeSafe(data)
	if err != nil {
		return nav.BrowseQuit, fmt.Errorf("decode image: %w", err)
	}
	theme := lang.GetTheme(cfg.Theme)
	proto := DetectProtocol()
	showMeta := false
	showHelp := false
	statusMsg := ""
	scaleMode := ModeFit
	zoom := 1.0

	if proto == ProtocolKitty && !cfg.NoColor {
		defer func() {
			_, _ = tty.Out().Write([]byte(KittyClearSeq))
		}()
	}

	render := func() error {
		w, h := tty.Size()
		bodyH := max(h-1, 1)
		scr := term.NewScreen(tty.Out())
		scr.BeginFrame()
		dst := scr.Buf()
		if proto == ProtocolKitty && !cfg.NoColor {
			dst.WriteString(KittyClearSeq)
		}
		dst.WriteString(term.ClearScreen)

		if showHelp {
			for i := 0; i < bodyH; i++ {
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		} else if showMeta {
			for i := 0; i < bodyH && i < len(metaLines); i++ {
				cut, _ := term.SliceCols(metaLines[i], 0, w)
				dst.WriteString(cut)
				dst.WriteString(term.ClearEOL)
				dst.WriteString("\r\n")
			}
			for i := len(metaLines); i < bodyH; i++ {
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		} else if proto == ProtocolKitty && zoom == 1.0 && !cfg.NoColor {
			if seq, err := EncodeKittyMode(img, w, bodyH, scaleMode); err == nil {
				dst.WriteString(seq)
			}
			fmt.Fprintf(dst, "\x1b[%d;1H", h)
		} else {
			maxCols := max(int(float64(w)*zoom), 4)
			if maxCols > w {
				maxCols = w
			}
			maxRows := max(int(float64(bodyH)*zoom), 2)
			if maxRows > bodyH {
				maxRows = bodyH
			}
			lines := RenderHalfBlock(img, maxCols, maxRows)
			for i := 0; i < bodyH; i++ {
				if i < len(lines) {
					dst.WriteString(lines[i])
				}
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		}

		if !cfg.NoColor {
			dst.WriteString(theme.StatusBar)
		}
		b := img.Bounds()
		hints := "?:help  z:size  m:meta  y:copy  +/-:zoom  q:quit"
		if cfg.Browse {
			hints = "?:help  ◀/▶:sibling  Home/u:dir  z:size  m:meta  y:copy  q:quit"
		}
		status := fmt.Sprintf(" %s (%s %dx%d) [%s] │ %s",
			filepath.Base(name), strings.ToUpper(format), b.Dx(), b.Dy(), scaleMode, hints)
		if statusMsg != "" {
			status = " " + statusMsg
		}
		cut, used := term.SliceCols(status, 0, w)
		dst.WriteString(cut)
		if used < w {
			dst.WriteString(strings.Repeat(" ", w-used))
		}
		if !cfg.NoColor {
			dst.WriteString(term.Reset)
		}
		if showHelp {
			term.RenderOverlay(dst, w, h, "Image Viewer Help", []string{
				"z                Cycle scale mode (fit, wide, orig)",
				"+ / -            Zoom in / out (half-block mode)",
				"m / i            Toggle EXIF and image metadata",
				"y                Copy file path (OSC 52)",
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
			switch ev.Kind {
			case term.KeyCtrlC, term.KeyEsc:
				return nav.BrowseQuit, nil
			case term.KeyLeft:
				if cfg.Browse {
					return nav.BrowsePrevSibling, nil
				}
			case term.KeyRight:
				if cfg.Browse {
					return nav.BrowseNextSibling, nil
				}
			case term.KeyUp, term.KeyHome:
				if cfg.Browse {
					return nav.BrowseParentDir, nil
				}
				if ev.Kind == term.KeyHome {
					return nav.BrowseQuit, nil
				}
			case term.KeyRune:
				switch ev.Rune {
				case 'q':
					return nav.BrowseQuit, nil
				case '?':
					showHelp = true
				case 'y':
					_ = term.CopyOSC52(tty.Out(), name)
					statusMsg = "copied path: " + filepath.Base(name)
				case 'u':
					if cfg.Browse {
						return nav.BrowseParentDir, nil
					}
				case 'm', 'i':
					showMeta = !showMeta
				case 'z':
					scaleMode = (scaleMode + 1) % 3
					zoom = 1.0
				case '+', '=':
					if zoom < 1.0 {
						zoom = min(zoom+0.15, 1.0)
					}
				case '-':
					zoom = max(zoom-0.15, 0.25)
				}
			}
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		}
	}
}
