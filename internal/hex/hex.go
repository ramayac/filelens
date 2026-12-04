package hex

import (
	"bytes"
	"fmt"
)

const maxPreviewBytes = 1024 * 1024 // 1 MiB cap for instant hex dump rendering

// Dump formats binary data as a canonical 16-byte-per-row hex + ASCII dump.
func Dump(data []byte) []byte {
	truncated := false
	if len(data) > maxPreviewBytes {
		data = data[:maxPreviewBytes]
		truncated = true
	}
	var out bytes.Buffer
	out.Grow((len(data)/16 + 2) * 80)

	for off := 0; off < len(data); off += 16 {
		fmt.Fprintf(&out, "%08x  ", off)
		end := off + 16
		if end > len(data) {
			end = len(data)
		}
		for i := off; i < off+16; i++ {
			if i == off+8 {
				out.WriteByte(' ')
			}
			if i < end {
				fmt.Fprintf(&out, "%02x ", data[i])
			} else {
				out.WriteString("   ")
			}
		}
		out.WriteString(" |")
		for i := off; i < end; i++ {
			b := data[i]
			if b >= 0x20 && b <= 0x7e {
				out.WriteByte(b)
			} else {
				out.WriteByte('.')
			}
		}
		out.WriteString("|\n")
	}
	if truncated {
		fmt.Fprintf(&out, "\n... truncated after %d bytes ...\n", maxPreviewBytes)
	}
	return out.Bytes()
}
