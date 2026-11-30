package model

import (
	"errors"
	"io"
	"os"
	"os/exec"
)

// composeOutputLimit caps how many bytes of each stream a compose command keeps
// for the output overlay. The run itself is not limited: this only bounds what
// survives in memory after the terminal has already shown it.
const composeOutputLimit = 256 << 10

// composeRunner implements tea.ExecCommand for one `docker compose` invocation.
//
// Bubble Tea hands the terminal to Run, so the command's output goes straight to
// the injected terminal writer. The same bytes are teed into a bounded tail
// buffer, which the UI shows after the TUI resumes if the command failed.
type composeRunner struct {
	args []string
	env  []string

	stdout *tailBuffer
	stderr *tailBuffer

	stdin io.Reader
	outW  io.Writer
	errW  io.Writer

	code int
}

func newComposeRunner(args, env []string) *composeRunner {
	return &composeRunner{
		args:   args,
		env:    env,
		stdout: &tailBuffer{limit: composeOutputLimit},
		stderr: &tailBuffer{limit: composeOutputLimit},
	}
}

func (r *composeRunner) SetStdin(in io.Reader) { r.stdin = in }

// SetStdout ignores a nil writer so the tail buffer still captures output.
func (r *composeRunner) SetStdout(out io.Writer) {
	if out != nil {
		r.outW = out
	}
}

// SetStderr ignores a nil writer so the tail buffer still captures output.
func (r *composeRunner) SetStderr(err io.Writer) {
	if err != nil {
		r.errW = err
	}
}

// Run executes the compose CLI directly (no shell). A non-zero exit is returned
// as the *exec.ExitError itself after recording its code, because the Bubble Tea
// callback decides what to show based on it.
func (r *composeRunner) Run() error {
	if len(r.args) == 0 {
		r.code = -1
		return errors.New("compose command is empty")
	}

	cmd := exec.Command(r.args[0], r.args[1:]...)
	if r.env != nil {
		cmd.Env = r.env
	}
	if r.stdin != nil {
		cmd.Stdin = r.stdin
	} else {
		cmd.Stdin = os.Stdin
	}
	cmd.Stdout = teeWriter(r.outW, r.stdout)
	cmd.Stderr = teeWriter(r.errW, r.stderr)

	err := cmd.Run()
	if err == nil {
		r.code = 0
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		r.code = exitErr.ExitCode()
	} else {
		r.code = -1
	}
	return err
}

func (r *composeRunner) exitCode() int         { return r.code }
func (r *composeRunner) stdoutString() string  { return r.stdout.String() }
func (r *composeRunner) stderrString() string  { return r.stderr.String() }
func (r *composeRunner) stdoutTruncated() bool { return r.stdout.Truncated() }
func (r *composeRunner) stderrTruncated() bool { return r.stderr.Truncated() }

// teeWriter fans output out to the terminal and the tail buffer. With no
// terminal writer injected, the tail buffer alone receives it.
func teeWriter(terminal io.Writer, tail *tailBuffer) io.Writer {
	if terminal == nil {
		return tail
	}
	return io.MultiWriter(terminal, tail)
}

// tailBuffer keeps at most limit bytes, always the most recent ones, so an
// unbounded command cannot grow memory forever. Truncated reports whether any
// earlier bytes were dropped.
type tailBuffer struct {
	limit     int
	data      []byte
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if t.limit <= 0 {
		if len(p) > 0 {
			t.truncated = true
		}
		return len(p), nil
	}
	// A single write longer than the limit: only its tail can survive, and any
	// bytes held from previous writes are older still.
	if len(p) > t.limit {
		t.data = append(t.data[:0], p[len(p)-t.limit:]...)
		t.truncated = true
		return len(p), nil
	}
	if over := len(t.data) + len(p) - t.limit; over > 0 {
		copy(t.data, t.data[over:])
		t.data = t.data[:len(t.data)-over]
		t.truncated = true
	}
	t.data = append(t.data, p...)
	return len(p), nil
}

func (t *tailBuffer) String() string  { return string(t.data) }
func (t *tailBuffer) Truncated() bool { return t.truncated }
