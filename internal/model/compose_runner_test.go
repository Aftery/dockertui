//go:build !windows

package model

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposeRunnerTeesOutputAndReportsExitCode(t *testing.T) {
	r := newComposeRunner([]string{"sh", "-c", "printf out; printf err >&2; exit 7"}, nil)
	var termOut, termErr bytes.Buffer
	r.SetStdout(&termOut)
	r.SetStderr(&termErr)
	r.SetStdin(strings.NewReader(""))
	err := r.Run()
	require.Error(t, err)
	assert.Equal(t, 7, r.exitCode())
	assert.Equal(t, "out", termOut.String())
	assert.Contains(t, r.stdout.String(), "out")
	assert.Contains(t, r.stderr.String(), "err")
}

func TestTailBufferKeepsTailAndMarksTruncated(t *testing.T) {
	tb := &tailBuffer{limit: 4}
	tb.Write([]byte("abcdef"))
	assert.Equal(t, "cdef", tb.String())
	assert.True(t, tb.Truncated())
}
