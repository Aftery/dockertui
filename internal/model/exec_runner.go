package model

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	term "github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"
)

const (
	// execResizeDebounce collapses a burst of SIGWINCH signals into one resize.
	execResizeDebounce = 50 * time.Millisecond
	// execShutdownGrace bounds how long Run waits for the output copier after
	// the connection is closed.
	execShutdownGrace = 2 * time.Second
	// execExitCodeTimeout bounds the post-session inspect call.
	execExitCodeTimeout = 3 * time.Second
)

// execRunnerResult is what the runner learned about the session. It is written
// only by Run before it returns, and read by the Bubble Tea callback afterwards.
type execRunnerResult struct {
	ExitCode int
	Detached bool
	Err      error
}

// execRunner implements tea.ExecCommand for one container exec session.
//
// Bubble Tea calls Run after releasing the terminal (AltScreen exited, cooked
// mode restored, its own input reader cancelled) and wires SetStdin/SetStdout to
// the program's own input and output. Everything the session needs to do to the
// terminal — raw mode, size, SIGWINCH — therefore has to happen here, and
// everything it starts must be finished before Run returns: leaving a goroutine
// blocked on the terminal fd would race the reader Bubble Tea re-creates.
type execRunner struct {
	cli         dockerx.Client
	containerID string
	argv        []string
	tty         bool
	detachKeys  []byte
	fallbackRow uint
	fallbackCol uint

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer

	result execRunnerResult

	// sizeFn is a test seam for the terminal size query.
	sizeFn func(uintptr) (width, height int, err error)
}

type execRunnerConfig struct {
	client       dockerx.Client
	containerID  string
	argv         []string
	tty          bool
	detachKeys   []byte
	fallbackRows uint
	fallbackCols uint
}

func newExecRunner(cfg execRunnerConfig) *execRunner {
	keys := cfg.detachKeys
	if len(keys) == 0 {
		keys = []byte{0x1d, 0x1b}
	}
	return &execRunner{
		cli:         cfg.client,
		containerID: cfg.containerID,
		argv:        cfg.argv,
		tty:         cfg.tty,
		detachKeys:  keys,
		fallbackRow: cfg.fallbackRows,
		fallbackCol: cfg.fallbackCols,
		sizeFn:      term.GetSize,
	}
}

func (r *execRunner) SetStdin(in io.Reader)   { r.stdin = in }
func (r *execRunner) SetStdout(out io.Writer) { r.stdout = out }
func (r *execRunner) SetStderr(err io.Writer) { r.stderr = err }

// normalize fills in the streams Bubble Tea normally injects. A nil stream would
// panic deep inside io.Copy/cancelreader, so an inert substitute is used instead.
func (r *execRunner) normalize() {
	if r.stdin == nil {
		r.stdin = strings.NewReader("")
	}
	if r.stdout == nil {
		r.stdout = io.Discard
	}
	if r.stderr == nil {
		r.stderr = io.Discard
	}
}

// Run performs the handover. It returns an error only when the session could not
// be established or the stream genuinely failed; a user detach is a normal exit.
func (r *execRunner) Run() error {
	r.normalize()
	if r.cli == nil {
		r.result.Err = errors.New("docker client is nil")
		return r.result.Err
	}
	rows, cols := r.initialSize()

	opts := dockerx.ExecOptions{
		Cmd:  r.argv,
		TTY:  r.tty,
		Rows: rows,
		Cols: cols,
	}

	session, stream, err := r.cli.Exec(context.Background(), r.containerID, opts)
	if err != nil {
		r.result.Err = err
		return err
	}
	var closeOnce sync.Once
	closeSession := func() {
		closeOnce.Do(func() {
			_ = session.Close()
			_ = stream.Close()
		})
	}
	defer closeSession()

	// Raw mode: without it the tty line-buffers and echoes, so the container's
	// own line discipline would fight ours.
	if fd, ok := fdOf(r.stdin); ok && term.IsTerminal(fd) {
		if state, rerr := term.MakeRaw(fd); rerr == nil {
			defer func() { _ = term.Restore(fd, state) }()
		}
	}

	sigCh, stopSignals := execSignals()
	defer stopSignals()

	detachCh := make(chan string, 1)
	var detachOnce sync.Once
	detach := func(reason string) {
		detachOnce.Do(func() {
			detachCh <- reason
			close(detachCh)
		})
	}

	// Resize fan-out: SIGWINCH arrives as a burst while the user drags the
	// window, so only the last size is forwarded.
	stopWinch := make(chan struct{})
	var winchWG sync.WaitGroup
	if sigCh != nil {
		winchWG.Add(1)
		go func() {
			defer winchWG.Done()
			var timer *time.Timer
			defer func() {
				if timer != nil {
					timer.Stop()
				}
			}()
			for {
				select {
				case <-stopWinch:
					return
				case sig, ok := <-sigCh:
					if !ok {
						return
					}
					if isWinchSignal(sig) {
						if timer != nil {
							timer.Stop()
						}
						timer = time.AfterFunc(execResizeDebounce, func() {
							nr, nc := r.currentSize()
							_ = session.Resize(nr, nc)
						})
						continue
					}
					// SIGINT/SIGTERM: in raw mode Ctrl+C is a forwarded byte,
					// so a real signal means the session is being torn down.
					detach("signal")
					return
				}
			}
		}()
	}

	outDone := make(chan error, 1)
	go func() {
		_, cerr := io.Copy(r.stdout, stream)
		outDone <- cerr
	}()

	// stdin → session. A cancelreader lets the read be interrupted so no
	// goroutine is left holding the terminal fd when Run returns.
	cr, crErr := cancelreader.NewReader(r.stdin)
	if crErr != nil {
		closeSession()
		select {
		case err := <-outDone:
			_ = err
		case <-time.After(execShutdownGrace):
		}
		r.result.Err = crErr
		return crErr
	}

	stdinDone := make(chan struct{})
	go func() {
		defer close(stdinDone)
		buf := make([]byte, 4096)
		for {
			n, rerr := cr.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				if idx := indexDetachKey(chunk, r.detachKeys); idx >= 0 {
					if idx > 0 {
						_, _ = stream.Write(chunk[:idx])
					}
					detach("detach key")
					return
				}
				if _, werr := stream.Write(chunk); werr != nil {
					// The write side is gone, so the session is over.
					detach("input closed")
					return
				}
			}
			if rerr != nil {
				// stdin EOF is not a detach: the caller simply has nothing
				// more to send, so half-close the write side and let the
				// remote process decide when to exit. A stream that cannot
				// half-close would wait forever, so end the session instead.
				if !closeWriteSide(stream) {
					detach("input eof")
				}
				return
			}
		}
	}()

	reason := "exit"
	var streamErr error
	select {
	case <-detachCh:
		reason = "detach"
	case err := <-outDone:
		if err != nil && !isClosedConnErr(err) {
			streamErr = err
			reason = "stream error"
		}
	}

	// Ordered shutdown: stop the resize watcher, interrupt the stdin read and
	// wait for both goroutines, then close the connection. The stdin wait is
	// bounded because a cancelreader on a non-file reader cannot always
	// interrupt a blocked Read; the connection close below frees it anyway.
	close(stopWinch)
	_ = cr.Cancel()
	select {
	case <-stdinDone:
	case <-time.After(execShutdownGrace):
	}
	winchWG.Wait()
	closeSession()

	select {
	case err := <-outDone:
		_ = err
	case <-time.After(execShutdownGrace):
	}

	switch reason {
	case "detach":
		r.result.Detached = true
		r.result.ExitCode = -1
	case "stream error":
		r.result.Err = streamErr
		r.result.ExitCode = -1
	default:
		ctx, cancel := context.WithTimeout(context.Background(), execExitCodeTimeout)
		code, ierr := session.ExitCode(ctx)
		cancel()
		if ierr != nil {
			// A missing exit code is not worth failing the whole return path
			// for: the session itself already ended cleanly.
			r.result.ExitCode = -1
			return nil
		}
		r.result.ExitCode = code
	}
	return nil
}

// initialSize prefers the real terminal size and falls back to the TUI's last
// known dimensions (non-tty stdin in tests, or a redirect).
func (r *execRunner) initialSize() (uint, uint) {
	rows, cols := r.currentSize()
	if rows == 0 || cols == 0 {
		return r.fallbackRow, r.fallbackCol
	}
	return rows, cols
}

func (r *execRunner) currentSize() (uint, uint) {
	// Prefer the output side (what the session actually draws into), then the
	// input side: raw mode is applied to the input fd, so either can carry the
	// real geometry.
	for _, stream := range []any{r.stdout, r.stdin} {
		fd, ok := fdOf(stream)
		if !ok || !term.IsTerminal(fd) {
			continue
		}
		sizeFn := r.sizeFn
		if sizeFn == nil {
			sizeFn = term.GetSize
		}
		if w, h, err := sizeFn(fd); err == nil && w > 0 && h > 0 {
			return uint(h), uint(w)
		}
	}
	return 0, 0
}

// indexDetachKey reports the index of a detach byte in chunk, or -1.
//
// A lone Esc byte is special: it detaches only when it is the entire chunk,
// because every escape sequence (arrows, Alt+key, function keys) also starts
// with 0x1b and is delivered as one write. The other detach keys (Ctrl+] by
// default) are checked anywhere in the chunk.
func indexDetachKey(chunk []byte, keys []byte) int {
	if len(chunk) == 0 {
		return -1
	}
	for i, b := range chunk {
		for _, k := range keys {
			if b != k {
				continue
			}
			if b == 0x1b && len(chunk) != 1 {
				continue
			}
			return i
		}
	}
	return -1
}

// closeWriteSide half-closes the write direction when the stream supports it, so
// the remote process sees EOF while output keeps flowing until it exits. It
// reports whether the half-close was possible.
func closeWriteSide(stream io.ReadWriteCloser) bool {
	type closeWriter interface{ CloseWrite() error }
	if cw, ok := stream.(closeWriter); ok {
		return cw.CloseWrite() == nil
	}
	return false
}

// isClosedConnErr reports whether err is the ordinary "connection went away"
// noise produced when we close the session ourselves.
func isClosedConnErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "closed network connection") ||
		strings.Contains(msg, "use of closed") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset")
}

// fdOf extracts a file descriptor from an io.Reader/Writer when it has one.
func fdOf(v any) (uintptr, bool) {
	type fder interface{ Fd() uintptr }
	if f, ok := v.(fder); ok {
		return f.Fd(), true
	}
	return 0, false
}
