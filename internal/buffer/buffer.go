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
	mu        sync.RWMutex
	name      string
	path      string // non-empty for reloadable regular files
	data      []byte
	mapped    bool // true when data is backed by unix.Mmap
	gzipped   bool
	lines     []int64 // byte offset of every stride-th line start
	stride    int     // 1 for dense index, SparseStride (64) for huge files (>64 MiB)
	lineCount int     // total indexed lines
	done      bool    // true once all bytes have been loaded and indexed
	err       error
	onChunk   chan struct{} // non-blocking signal when async reader/indexer appends lines
	cancelIdx chan struct{} // closed by Close() to stop background mmap indexer
	idxDone   chan struct{} // closed when background mmap indexer exits
}

const (
	// MaxGzipBytes caps transparent .gz decompression to defend against gzip bombs.
	MaxGzipBytes = 64 * 1024 * 1024
	// MaxNonRegularBytes caps reads from FIFOs / non-regular streams opened by path.
	MaxNonRegularBytes = 64 * 1024 * 1024
	// MmapThreshold uses read-only mmap only for files >= 4 MiB; smaller files are read
	// into memory so in-place truncation (e.g. `> app.log`) can never trigger SIGBUS.
	MmapThreshold = 4 * 1024 * 1024
	// SparseIndexThreshold switches to 64x-smaller sparse line indexing + background
	// indexing for huge files (e.g. 2 GB - 10 GB logs) so startup is instant and RAM stays tiny.
	SparseIndexThreshold = 64 * 1024 * 1024
	// SparseStride stores 1 byte offset per 64 lines for files above SparseIndexThreshold.
	SparseStride = 64
	// InitialSyncIndexBytes is the prefix indexed synchronously (<2 ms) before rendering frame 1.
	InitialSyncIndexBytes = 4 * 1024 * 1024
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

// ReadHead validates path safety and reads up to n leading bytes (returning empty bytes for /dev/null).
func ReadHead(path string, n int) ([]byte, os.FileInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if err := ValidatePathMode(path, fi); err != nil {
		return nil, nil, err
	}
	if filepath.Clean(path) == "/dev/null" && fi.Mode()&os.ModeCharDevice != 0 {
		return nil, fi, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return nil, nil, err
	}
	return buf[:readN], fi, nil
}

// ReadFileBounded validates path safety and reads up to maxBytes, reporting whether the file exceeded maxBytes.
func ReadFileBounded(path string, maxBytes int64) ([]byte, os.FileInfo, bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil, false, err
	}
	if err := ValidatePathMode(path, fi); err != nil {
		return nil, nil, false, err
	}
	if filepath.Clean(path) == "/dev/null" && fi.Mode()&os.ModeCharDevice != 0 {
		return nil, fi, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, false, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, nil, false, err
	}
	truncated := false
	if int64(len(raw)) > maxBytes {
		raw = raw[:maxBytes]
		truncated = true
	}
	return raw, fi, truncated, nil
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
				if size > SparseIndexThreshold {
					b.stride = SparseStride
					b.done = false
					b.onChunk = make(chan struct{}, 1)
					b.cancelIdx = make(chan struct{})
					b.idxDone = make(chan struct{})
					firstEnd := min(len(mapped), InitialSyncIndexBytes)
					b.buildIndexRangeLocked(0, firstEnd)
					go b.indexMmapAsync(firstEnd)
					return b, nil
				}
				b.stride = 1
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
	b.buildIndexRangeLocked(fromOffset, len(b.data))
}

func (b *Buffer) buildIndexRangeLocked(fromOffset, endOffset int) {
	if endOffset <= 0 || len(b.data) == 0 {
		if len(b.data) == 0 {
			b.lines = nil
			b.lineCount = 0
		}
		return
	}
	if endOffset > len(b.data) {
		endOffset = len(b.data)
	}
	stride := b.stride
	if stride <= 0 {
		stride = 1
		b.stride = 1
	}
	if b.lineCount == 0 {
		b.lines = append(b.lines, 0)
		b.lineCount = 1
	}
	pos := fromOffset
	if fromOffset > 0 && b.data[fromOffset-1] == '\n' {
		if b.lineCount%stride == 0 {
			b.lines = append(b.lines, int64(fromOffset))
		}
		b.lineCount++
	}
	for pos < endOffset {
		idx := bytes.IndexByte(b.data[pos:endOffset], '\n')
		if idx < 0 {
			break
		}
		next := pos + idx + 1
		if next < endOffset {
			if b.lineCount%stride == 0 {
				b.lines = append(b.lines, int64(next))
			}
			b.lineCount++
		}
		pos = next
	}
}

func (b *Buffer) indexMmapAsync(startOffset int) {
	defer close(b.idxDone)
	const chunkBytes = 16 * 1024 * 1024 // 16 MiB chunks so cancellation is prompt
	pos := startOffset
	total := len(b.data)
	for pos < total {
		select {
		case <-b.cancelIdx:
			return
		default:
		}
		end := min(pos+chunkBytes, total)
		b.mu.Lock()
		b.buildIndexRangeLocked(pos, end)
		b.mu.Unlock()
		select {
		case b.onChunk <- struct{}{}:
		default:
		}
		pos = end
	}
	b.mu.Lock()
	b.done = true
	b.mu.Unlock()
	select {
	case b.onChunk <- struct{}{}:
	default:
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
	oldCancel := b.cancelIdx
	oldIdxDone := b.idxDone
	b.data = fresh.data
	b.mapped = fresh.mapped
	b.gzipped = fresh.gzipped
	b.lines = fresh.lines
	b.stride = fresh.stride
	b.lineCount = fresh.lineCount
	b.done = fresh.done
	b.cancelIdx = fresh.cancelIdx
	b.idxDone = fresh.idxDone
	b.mu.Unlock()

	if oldCancel != nil {
		close(oldCancel)
		<-oldIdxDone
	}
	if oldMapped && len(oldData) > 0 {
		_ = unix.Munmap(oldData)
	}
	return nil
}

// Close releases any mmap backing memory and stops any background indexer cleanly.
func (b *Buffer) Close() error {
	b.mu.Lock()
	cancel := b.cancelIdx
	idxDone := b.idxDone
	b.cancelIdx = nil
	b.idxDone = nil
	b.mu.Unlock()

	if cancel != nil {
		close(cancel)
		<-idxDone
	}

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

// Err returns any read error encountered while streaming an async input source.
func (b *Buffer) Err() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.err
}

// Updates returns a channel notified when async streaming appends data.
func (b *Buffer) Updates() <-chan struct{} {
	return b.onChunk
}

// LineCount returns the number of lines indexed so far.
func (b *Buffer) LineCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lineCount
}

// Line returns line i (0-based) without trailing \r or \n.
// The returned slice is a copy-safe view when static; callers must not mutate it.
func (b *Buffer) Line(i int) []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if i < 0 || i >= b.lineCount {
		return nil
	}
	var start, end int64
	stride := b.stride
	if stride <= 1 {
		start = b.lines[i]
		if i+1 < len(b.lines) {
			end = b.lines[i+1]
		} else {
			end = int64(len(b.data))
		}
	} else {
		chunk := i / stride
		if chunk >= len(b.lines) {
			return nil
		}
		pos := int(b.lines[chunk])
		rem := i % stride
		for r := 0; r < rem; r++ {
			nl := bytes.IndexByte(b.data[pos:], '\n')
			if nl < 0 {
				return nil
			}
			pos += nl + 1
		}
		start = int64(pos)
		if nl := bytes.IndexByte(b.data[pos:], '\n'); nl >= 0 {
			end = int64(pos + nl + 1)
		} else {
			end = int64(len(b.data))
		}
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
	if !b.done && !b.mapped {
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
