// Package stream manages concurrent log and stats streams for Docker containers.
package stream

import (
	"bytes"
	"strings"
	"sync"
	"unicode"

	"github.com/aftery/dockertui/internal/dockerx"
)

// DefaultLogBufferLines is the default maximum number of log lines retained by LogBuffer.
const DefaultLogBufferLines = 5000

// LogBuffer is a thread-safe fixed-capacity ring buffer of container log lines.
type LogBuffer struct {
	mu   sync.RWMutex
	buf  []dockerx.LogLine
	head int
	size int
}

// NewLogBuffer creates a LogBuffer with the given line capacity.
// Non-positive capacities default to DefaultLogBufferLines.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = DefaultLogBufferLines
	}
	return &LogBuffer{
		buf: make([]dockerx.LogLine, capacity),
	}
}

// Append adds one or more log lines, evicting the oldest lines when at capacity.
func (b *LogBuffer) Append(lines ...dockerx.LogLine) {
	if len(lines) == 0 {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	capN := len(b.buf)
	if len(lines) >= capN {
		copy(b.buf, lines[len(lines)-capN:])
		b.head = 0
		b.size = capN
		return
	}

	for _, line := range lines {
		if b.size < capN {
			idx := (b.head + b.size) % capN
			b.buf[idx] = line
			b.size++
		} else {
			b.buf[b.head] = line
			b.head = (b.head + 1) % capN
		}
	}
}

// Lines returns a chronological snapshot of all buffered log lines.
func (b *LogBuffer) Lines() []dockerx.LogLine {
	b.mu.RLock()
	defer b.mu.RUnlock()

	out := make([]dockerx.LogLine, b.size)
	if b.size == 0 {
		return out
	}

	capN := len(b.buf)
	first := min(b.size, capN-b.head)
	copy(out, b.buf[b.head:b.head+first])
	if first < b.size {
		copy(out[first:], b.buf[:b.size-first])
	}
	return out
}

// Len returns the number of lines currently stored in the buffer.
func (b *LogBuffer) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.size
}

// Clear removes all stored log lines while retaining the underlying capacity.
func (b *LogBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()

	clear(b.buf)
	b.head = 0
	b.size = 0
}

// SanitizeUTF8 converts invalid UTF-8 sequences to "?", strips trailing CR/LF,
// and removes non-printable control characters while preserving tabs.
func SanitizeUTF8(b []byte) string {
	trimmed := bytes.TrimRight(b, "\r\n")
	if len(trimmed) == 0 {
		return ""
	}
	valid := bytes.ToValidUTF8(trimmed, []byte("?"))

	var sb strings.Builder
	sb.Grow(len(valid))
	for _, r := range string(valid) {
		if r == '\t' || !unicode.IsControl(r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
