package buffer

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

// Buffer stores file or stream bytes with a zero-GC []int64 line-offset index.
// For regular files it uses read-only mmap; for pipes it streams asynchronously.
type Buffer struct {
	mu      sync.RWMutex
	name    string
	path    string // non-empty for reloadable regular files
	data    []byte
	mapped  bool // true when data is backed by unix.Mmap
	gzipped bool
	lines   []int64 // byte offset of the start of each line
	done    bool    // true once all bytes have been loaded
	err     error
	onChunk chan struct{} // non-blocking signal when async reader appends data
}

const (
	// MaxGzipBytes caps transparent .gz decompression to defend against gzip bombs.
	MaxGzipBytes = 64 * 1024 * 1024
	// MaxNonRegularBytes caps reads from FIFOs / non-regular streams opened by path.
	MaxNonRegularBytes = 64 * 1024 * 1024
	// MmapThreshold uses read-only mmap only for files >= 4 MiB; smaller files are read
	// into memory so in-place truncation (e.g. `> app.log`) can never trigger SIGBUS.
	MmapThreshold = 4 * 1024 * 1024
)

// ValidatePathMode rejects directories, sockets, and device nodes (except /dev/null)
// to prevent OOM or hangs on /dev/zero, /dev/urandom, or blocking sockets.
func ValidatePathMode(path string, fi os.FileInfo) error {
	mode := fi.Mode()
	if mode.IsDir() {
		return &os.PathError{Op: "open", Path: path, Err: unix.EISDIR}
	}
	if mode&os.ModeSocket != 0 {
		return &os.PathError{Op: "open", Path: path, Err: unix.EOPNOTSUPP}
	}
	if mode&(os.ModeDevice|os.ModeCharDevice) != 0 {
		if filepath.Clean(path) == "/dev/null" {
			return nil
		}
		return &os.PathError{Op: "open", Path: path, Err: unix.EPERM}
	}
	return nil
}

// OpenFile opens path using read-only mmap (falling back to bounded reads for empty/FIFO files).
// Transparently decompresses gzip files when gzip magic bytes (0x1f 0x8b) are detected.
func OpenFile(path string) (*Buffer, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := ValidatePathMode(path, fi); err != nil {
		return nil, err
	}
	if filepath.Clean(path) == "/dev/null" && fi.Mode()&os.ModeCharDevice != 0 {
		return FromBytes(path, nil), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b := &Buffer{
		name: path,
		path: path,
		done: true,
	}

	size := fi.Size()
	if fi.Mode().IsRegular() && size > 0 {
		// Sniff first 2 bytes for gzip before deciding mmap vs decompress.
		var hdr [2]byte
		n, _ := f.ReadAt(hdr[:], 0)
		if n == 2 && hdr[0] == 0x1f && hdr[1] == 0x8b {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			gr, err := gzip.NewReader(f)
			if err != nil {
				return nil, err
			}
			defer gr.Close()
			raw, err := io.ReadAll(io.LimitReader(gr, MaxGzipBytes+1))
			if err != nil {
				return nil, err
			}
			if len(raw) > MaxGzipBytes {
				raw = raw[:MaxGzipBytes]
			}
			b.data = raw
			b.gzipped = true
			b.buildIndexLocked(0)
			return b, nil
		}

		if size >= MmapThreshold {
			mapped, err := unix.Mmap(int(f.Fd()), 0, int(size), unix.PROT_READ, unix.MAP_PRIVATE)
			if err == nil {
				b.data = mapped
				b.mapped = true
				b.buildIndexLocked(0)
				return b, nil
			}
		}
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxNonRegularBytes))
	if err != nil {
		return nil, err
	}
	b.data = raw
	b.buildIndexLocked(0)
	return b, nil
}

// FromBytes wraps an in-memory byte slice (e.g., zip entry or transformed view).
func FromBytes(name string, data []byte) *Buffer {
	b := &Buffer{
		name: name,
		data: data,
		done: true,
	}
	b.buildIndexLocked(0)
	return b
}

// FromReaderAsync streams r in a background goroutine so the pager can render immediately.
func FromReaderAsync(name string, r io.Reader) *Buffer {
	b := &Buffer{
		name:    name,
		onChunk: make(chan struct{}, 1),
	}
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				b.mu.Lock()
				prevLen := len(b.data)
				b.data = append(b.data, buf[:n]...)
				b.buildIndexLocked(prevLen)
				b.mu.Unlock()
				select {
				case b.onChunk <- struct{}{}:
				default:
				}
			}
			if err != nil {
				b.mu.Lock()
				if err != io.EOF {
					b.err = err
				}
				b.done = true
				b.mu.Unlock()
				select {
				case b.onChunk <- struct{}{}:
				default:
				}
				return
			}
		}
	}()
	return b
}

// buildIndexLocked scans b.data starting at fromOffset using SIMD-accelerated bytes.IndexByte.
func (b *Buffer) buildIndexLocked(fromOffset int) {
	if len(b.data) == 0 {
		b.lines = nil
		return
	}
	if len(b.lines) == 0 {
		b.lines = append(b.lines, 0)
	}
	// If the previous chunk ended right after a '\n', remove the provisional trailing offset
	// only if we already added it; simpler: only add a new line start when there's a byte after '\n'.
	pos := fromOffset
	if fromOffset > 0 && b.data[fromOffset-1] == '\n' {
		// Previous chunk ended with '\n', and now we have new bytes starting at fromOffset.
		b.lines = append(b.lines, int64(fromOffset))
	}
	for pos < len(b.data) {
		idx := bytes.IndexByte(b.data[pos:], '\n')
		if idx < 0 {
			break
		}
		next := pos + idx + 1
		if next < len(b.data) {
			b.lines = append(b.lines, int64(next))
		}
		pos = next
	}
}

// Reload re-opens the underlying file from disk (for live reload / tail -f).
func (b *Buffer) Reload() error {
	b.mu.Lock()
	path := b.path
	b.mu.Unlock()
	if path == "" {
		return nil
	}
	fresh, err := OpenFile(path)
	if err != nil {
		return err
	}
	b.mu.Lock()
	oldData := b.data
	oldMapped := b.mapped
	b.data = fresh.data
	b.mapped = fresh.mapped
	b.gzipped = fresh.gzipped
	b.lines = fresh.lines
	b.done = true
	b.mu.Unlock()

	if oldMapped && len(oldData) > 0 {
		_ = unix.Munmap(oldData)
	}
	return nil
}

// Close releases any mmap backing memory.
func (b *Buffer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mapped && len(b.data) > 0 {
		err := unix.Munmap(b.data)
		b.data = nil
		b.mapped = false
		return err
	}
	return nil
}

// Name returns the display name of the buffer.
func (b *Buffer) Name() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.name
}

// Path returns the filesystem path, or "" for streams/in-memory buffers.
func (b *Buffer) Path() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.path
}

// Gzipped reports whether the buffer was transparently decompressed from gzip.
func (b *Buffer) Gzipped() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.gzipped
}

// Size returns the current byte length.
func (b *Buffer) Size() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return int64(len(b.data))
}

// Done reports whether loading has completed.
func (b *Buffer) Done() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.done
}

// Updates returns a channel notified when async streaming appends data.
func (b *Buffer) Updates() <-chan struct{} {
	return b.onChunk
}

// LineCount returns the number of lines indexed so far.
func (b *Buffer) LineCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.lines)
}

// Line returns line i (0-based) without trailing \r or \n.
// The returned slice is a copy-safe view when static; callers must not mutate it.
func (b *Buffer) Line(i int) []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if i < 0 || i >= len(b.lines) {
		return nil
	}
	start := b.lines[i]
	var end int64
	if i+1 < len(b.lines) {
		end = b.lines[i+1]
	} else {
		end = int64(len(b.data))
	}
	line := b.data[start:end]
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	// While an async stdin stream is still appending, return an isolated copy
	// so callers never alias b.data concurrently with append().
	if !b.done {
		cp := make([]byte, len(line))
		copy(cp, line)
		return cp
	}
	return line
}

// Bytes returns the underlying raw bytes (read-only).
func (b *Buffer) Bytes() []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.data
}

// Head returns up to n leading bytes (for magic/binary sniffing).
func (b *Buffer) Head(n int) []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.data) < n {
		return b.data
	}
	return b.data[:n]
}

// IsBinary checks the first 8 KB for NUL bytes.
func (b *Buffer) IsBinary() bool {
	return bytes.IndexByte(b.Head(8192), 0) >= 0
}

// LineEnding inspects up to the first 64 KB to classify line endings (LF, CRLF, Mixed, or None).
func (b *Buffer) LineEnding() string {
	sample := b.Head(65536)
	var lf, crlf int
	for i := 0; i < len(sample); i++ {
		if sample[i] == '\n' {
			if i > 0 && sample[i-1] == '\r' {
				crlf++
			} else {
				lf++
			}
		}
	}
	switch {
	case lf > 0 && crlf > 0:
		return "Mixed"
	case crlf > 0:
		return "CRLF"
	case lf > 0:
		return "LF"
	default:
		return "None"
	}
}
