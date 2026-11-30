package stream

import (
	"fmt"
	"sync"
	"testing"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogBufferWrapAroundAndClear(t *testing.T) {
	defaultBuf := NewLogBuffer(0)
	assert.Equal(t, DefaultLogBufferLines, cap(defaultBuf.buf))

	buf := NewLogBuffer(3)
	assert.Equal(t, 0, buf.Len())
	assert.Empty(t, buf.Lines())

	buf.Append(
		dockerx.LogLine{Stream: dockerx.StreamStdout, Text: "l1"},
		dockerx.LogLine{Stream: dockerx.StreamStdout, Text: "l2"},
	)
	assert.Equal(t, 2, buf.Len())

	buf.Append(
		dockerx.LogLine{Stream: dockerx.StreamStderr, Text: "l3"},
		dockerx.LogLine{Stream: dockerx.StreamStdout, Text: "l4"},
		dockerx.LogLine{Stream: dockerx.StreamStdout, Text: "l5"},
	)
	assert.Equal(t, 3, buf.Len())

	lines := buf.Lines()
	require.Len(t, lines, 3)
	assert.Equal(t, "l3", lines[0].Text)
	assert.Equal(t, dockerx.StreamStderr, lines[0].Stream)
	assert.Equal(t, "l4", lines[1].Text)
	assert.Equal(t, "l5", lines[2].Text)

	// Returned slice must be an isolated snapshot.
	lines[0].Text = "mutated"
	assert.Equal(t, "l3", buf.Lines()[0].Text)

	// Appending more lines than capacity keeps only the newest capacity lines.
	buf.Append(
		dockerx.LogLine{Text: "a"},
		dockerx.LogLine{Text: "b"},
		dockerx.LogLine{Text: "c"},
		dockerx.LogLine{Text: "d"},
		dockerx.LogLine{Text: "e"},
	)
	require.Len(t, buf.Lines(), 3)
	assert.Equal(t, []string{"c", "d", "e"}, []string{buf.Lines()[0].Text, buf.Lines()[1].Text, buf.Lines()[2].Text})

	buf.Clear()
	assert.Equal(t, 0, buf.Len())
	assert.Empty(t, buf.Lines())

	buf.Append(dockerx.LogLine{Text: "after-clear"})
	require.Len(t, buf.Lines(), 1)
	assert.Equal(t, "after-clear", buf.Lines()[0].Text)
}

func TestLogBufferConcurrentAccess(t *testing.T) {
	buf := NewLogBuffer(32)
	var wg sync.WaitGroup

	for w := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 200 {
				buf.Append(dockerx.LogLine{
					Stream: dockerx.StreamStdout,
					Text:   fmt.Sprintf("w%d-%d", worker, i),
				})
				_ = buf.Len()
				_ = buf.Lines()
			}
		}(w)
	}
	wg.Wait()
	assert.Equal(t, 32, buf.Len())
}

func TestSanitizeUTF8(t *testing.T) {
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{
			name: "plain with CRLF",
			in:   []byte("hello world\r\n"),
			want: "hello world",
		},
		{
			name: "preserve tab and unicode",
			in:   []byte("col1\tcol2\t中文🚀\n"),
			want: "col1\tcol2\t中文🚀",
		},
		{
			name: "invalid UTF-8 replaced",
			in:   []byte{'b', 'a', 'd', ':', 0xff, 0xfe, '!', '\n'},
			want: "bad:?!",
		},
		{
			name: "strip control chars keep tab",
			in:   []byte("a\x00b\x07c\x1bd\x7fe\tf\r\n"),
			want: "abcde\tf",
		},
		{
			name: "only newline",
			in:   []byte("\r\n"),
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SanitizeUTF8(tc.in))
		})
	}
}

func TestLogBufferFillExactlyToCapacity(t *testing.T) {
	buf := NewLogBuffer(4)
	for i := range 4 {
		buf.Append(dockerx.LogLine{Text: fmt.Sprintf("l%d", i)})
	}
	assert.Equal(t, 4, buf.Len())
	lines := buf.Lines()
	assert.Equal(t, "l0", lines[0].Text)
	assert.Equal(t, "l3", lines[3].Text)

	// One more append wraps exactly one line out.
	buf.Append(dockerx.LogLine{Text: "l4"})
	lines = buf.Lines()
	require.Len(t, lines, 4)
	assert.Equal(t, []string{"l1", "l2", "l3", "l4"}, texts(lines))
}

func texts(lines []dockerx.LogLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}
