package dockerx

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// execProbeClient answers ExecCommand with a scripted exit code per command, so
// shell detection can be tested without a daemon.
type execProbeClient struct {
	Client // embedded nil interface: only ExecCommand is exercised
	calls  [][]string
	code   func(cmd []string) int
	err    error
}

func (c *execProbeClient) ExecCommand(_ context.Context, _ string, opts ExecOptions) (ExecResult, error) {
	c.calls = append(c.calls, opts.Cmd)
	if c.err != nil {
		return ExecResult{}, c.err
	}
	code := 0
	if c.code != nil {
		code = c.code(opts.Cmd)
	}
	res := ExecResult{ExitCode: code}
	if code != 0 {
		res.Stderr = "not found"
	}
	return res, nil
}

// TestExecDefaultShellCandidatesOrder pins the probe order: an absolute $SHELL
// first, then bash, then sh.
func TestExecDefaultShellCandidatesOrder(t *testing.T) {
	got := DefaultShellCandidates("/usr/bin/fish")
	require.NotEmpty(t, got)
	assert.Equal(t, "/usr/bin/fish", got[0], "an absolute $SHELL is tried first")
	assert.Contains(t, got, "/bin/bash")
	assert.Contains(t, got, "/bin/sh")
}

// TestExecDefaultShellCandidatesIgnoresRelativeShell: a relative $SHELL would be
// resolved against root's PATH inside the container, not the caller's, so it is
// not a candidate.
func TestExecDefaultShellCandidatesIgnoresRelativeShell(t *testing.T) {
	got := DefaultShellCandidates("fish")
	assert.NotContains(t, got, "fish")
	assert.Equal(t, "/bin/bash", got[0])
}

// TestExecDetectShellPicksFirstSuccess.
func TestExecDetectShellPicksFirstSuccess(t *testing.T) {
	cli := &execProbeClient{
		code: func(cmd []string) int {
			if strings.HasPrefix(cmd[0], "/bin/bash") {
				return 127 // no bash in the image
			}
			return 0
		},
	}
	shell, err := DetectShell(context.Background(), cli, "c1", "")
	require.NoError(t, err)
	assert.Equal(t, "/bin/sh", shell)
	require.Len(t, cli.calls, 2, "probing stops at the first success")
	assert.Equal(t, []string{"/bin/bash", "-c", "true"}, cli.calls[0])
}

// TestExecDetectShellHonoursAbsoluteEnvShell: the user's shell wins when present.
func TestExecDetectShellHonoursAbsoluteEnvShell(t *testing.T) {
	cli := &execProbeClient{} // everything exits 0
	shell, err := DetectShell(context.Background(), cli, "c1", "/usr/bin/zsh")
	require.NoError(t, err)
	assert.Equal(t, "/usr/bin/zsh", shell)
}

// TestExecDetectShellDistrolessError explains the fallback instead of returning a
// bare failure.
func TestExecDetectShellDistrolessError(t *testing.T) {
	cli := &execProbeClient{code: func([]string) int { return 127 }}
	_, err := DetectShell(context.Background(), cli, "c1", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "distroless")
	assert.Contains(t, err.Error(), "/bin/busybox sh")
	assert.Len(t, cli.calls, len(DefaultShellCandidates("")), "every candidate is tried once")
}

// TestExecDetectShellNilClient guards the caller against a nil backend.
func TestExecDetectShellNilClient(t *testing.T) {
	_, err := DetectShell(context.Background(), nil, "c1", "")
	require.Error(t, err)
}

// TestExecDetectShellSurvivesStartErrors: some daemons report a missing binary as
// a start failure rather than a non-zero exit, which must not abort detection.
func TestExecDetectShellSurvivesStartErrors(t *testing.T) {
	cli := &execProbeClient{err: errors.New("exec: not found")}
	_, err := DetectShell(context.Background(), cli, "c1", "")
	require.Error(t, err)
	assert.Len(t, cli.calls, len(DefaultShellCandidates("")), "a start error must not stop the probe")
}

// TestExecLimitedBufferTruncates keeps a runaway command from exhausting memory.
func TestExecLimitedBufferTruncates(t *testing.T) {
	var b limitedBuffer
	chunk := strings.Repeat("a", 4096)
	for i := 0; i < (execOutputLimit/len(chunk))+4; i++ {
		n, err := b.Write([]byte(chunk))
		require.NoError(t, err)
		require.Equal(t, len(chunk), n, "a writer must report the full length so the copy loop continues")
	}
	assert.LessOrEqual(t, len(b.String()), execOutputLimit)
	assert.True(t, b.truncated)
}

// TestExecLimitedBufferSmallWritesUnchanged.
func TestExecLimitedBufferSmallWritesUnchanged(t *testing.T) {
	var b limitedBuffer
	_, _ = b.Write([]byte("hello"))
	_, _ = b.Write([]byte(" world"))
	assert.Equal(t, "hello world", b.String())
	assert.False(t, b.truncated)
}
