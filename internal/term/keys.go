package term

import (
	"strconv"
	"unicode/utf8"
)

// KeyKind classifies decoded terminal input events.
type KeyKind uint8

const (
	KeyNone KeyKind = iota
	KeyRune
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyTab
	KeyShiftTab
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPgUp
	KeyPgDn
	KeyHome
	KeyEnd
	KeyCtrlC
	KeyCtrlD
	KeyCtrlU
	KeyCtrlO
	KeyMouseClick
	KeyMouseWheelUp
	KeyMouseWheelDown
)

// KeyEvent represents a decoded keyboard or SGR mouse event.
type KeyEvent struct {
	Kind   KeyKind
	Rune   rune
	MouseX int // 0-based column
	MouseY int // 0-based row
}

// ParseKey decodes the next input event from buf and returns (event, bytesConsumed).
func ParseKey(buf []byte) (KeyEvent, int) {
	if len(buf) == 0 {
		return KeyEvent{}, 0
	}

	b := buf[0]
	switch b {
	case 3: // Ctrl-C
		return KeyEvent{Kind: KeyCtrlC}, 1
	case 4: // Ctrl-D
		return KeyEvent{Kind: KeyCtrlD}, 1
	case 9: // Tab / Ctrl-I
		return KeyEvent{Kind: KeyTab}, 1
	case 13, 10: // CR / LF
		return KeyEvent{Kind: KeyEnter}, 1
	case 15: // Ctrl-O
		return KeyEvent{Kind: KeyCtrlO}, 1
	case 21: // Ctrl-U
		return KeyEvent{Kind: KeyCtrlU}, 1
	case 8, 127: // Backspace / DEL
		return KeyEvent{Kind: KeyBackspace}, 1
	case 0x1b: // ESC or escape sequence
		if len(buf) == 1 {
			return KeyEvent{Kind: KeyEsc}, 1
		}
		if buf[1] == '[' {
			return parseCSI(buf)
		}
		// Swallow terminal APC (\x1b_...\x1b\\), DCS (\x1bP...\x1b\\), and OSC (\x1b]...\x1b\\ or \x07) responses.
		if buf[1] == '_' || buf[1] == 'P' || buf[1] == ']' {
			return skipStringSeq(buf)
		}
		if buf[1] == 'O' && len(buf) >= 3 {
			switch buf[2] {
			case 'H':
				return KeyEvent{Kind: KeyHome}, 3
			case 'F':
				return KeyEvent{Kind: KeyEnd}, 3
			case 'A':
				return KeyEvent{Kind: KeyUp}, 3
			case 'B':
				return KeyEvent{Kind: KeyDown}, 3
			case 'C':
				return KeyEvent{Kind: KeyRight}, 3
			case 'D':
				return KeyEvent{Kind: KeyLeft}, 3
			}
		}
		return KeyEvent{Kind: KeyEsc}, 1
	default:
		r, size := utf8.DecodeRune(buf)
		if r == utf8.RuneError && size == 1 {
			return KeyEvent{Kind: KeyNone}, 1
		}
		return KeyEvent{Kind: KeyRune, Rune: r}, size
	}
}

func skipStringSeq(buf []byte) (KeyEvent, int) {
	isOSC := buf[1] == ']'
	for i := 2; i < len(buf); i++ {
		if isOSC && buf[i] == 0x07 {
			return KeyEvent{Kind: KeyNone}, i + 1
		}
		if buf[i] == 0x1b && i+1 < len(buf) && buf[i+1] == '\\' {
			return KeyEvent{Kind: KeyNone}, i + 2
		}
	}
	return KeyEvent{Kind: KeyNone}, len(buf)
}

func parseCSI(buf []byte) (KeyEvent, int) {
	if len(buf) < 3 {
		return KeyEvent{Kind: KeyEsc}, 1
	}

	// SGR Mouse: \x1b[<btn;x;yM or m
	if buf[2] == '<' {
		end := 3
		for end < len(buf) && buf[end] != 'M' && buf[end] != 'm' {
			end++
		}
		if end >= len(buf) {
			return KeyEvent{Kind: KeyEsc}, 1
		}
		pressed := buf[end] == 'M'
		ev := parseSGRMouse(string(buf[3:end]), pressed)
		return ev, end + 1
	}

	switch buf[2] {
	case 'A':
		return KeyEvent{Kind: KeyUp}, 3
	case 'B':
		return KeyEvent{Kind: KeyDown}, 3
	case 'C':
		return KeyEvent{Kind: KeyRight}, 3
	case 'D':
		return KeyEvent{Kind: KeyLeft}, 3
	case 'H':
		return KeyEvent{Kind: KeyHome}, 3
	case 'F':
		return KeyEvent{Kind: KeyEnd}, 3
	case 'Z':
		return KeyEvent{Kind: KeyShiftTab}, 3
	}

	// Numeric CSI: \x1b[5~ (PgUp), \x1b[6~ (PgDn), \x1b[1~ (Home), \x1b[4~ (End)
	end := 2
	for end < len(buf) && ((buf[end] >= '0' && buf[end] <= '9') || buf[end] == ';') {
		end++
	}
	if end < len(buf) && buf[end] == '~' {
		code := string(buf[2:end])
		switch code {
		case "1", "7":
			return KeyEvent{Kind: KeyHome}, end + 1
		case "4", "8":
			return KeyEvent{Kind: KeyEnd}, end + 1
		case "5":
			return KeyEvent{Kind: KeyPgUp}, end + 1
		case "6":
			return KeyEvent{Kind: KeyPgDn}, end + 1
		}
		return KeyEvent{Kind: KeyNone}, end + 1
	}
	return KeyEvent{Kind: KeyEsc}, 1
}

func parseSGRMouse(body string, pressed bool) KeyEvent {
	var parts [3]int
	idx := 0
	start := 0
	for i := 0; i <= len(body) && idx < 3; i++ {
		if i == len(body) || body[i] == ';' {
			n, _ := strconv.Atoi(body[start:i])
			parts[idx] = n
			idx++
			start = i + 1
		}
	}
	if idx < 3 {
		return KeyEvent{Kind: KeyNone}
	}
	btn, x, y := parts[0], parts[1]-1, parts[2]-1
	if btn == 64 {
		return KeyEvent{Kind: KeyMouseWheelUp, MouseX: x, MouseY: y}
	}
	if btn == 65 {
		return KeyEvent{Kind: KeyMouseWheelDown, MouseX: x, MouseY: y}
	}
	if pressed && btn == 0 {
		return KeyEvent{Kind: KeyMouseClick, MouseX: x, MouseY: y}
	}
	return KeyEvent{Kind: KeyNone}
}
