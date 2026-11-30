package dockerx

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

const (
	// defaultExecCmd is the fallback command for an interactive session.
	defaultExecCmd = "/bin/sh"
	// execEstablishTimeout bounds only the create+attach phase. It must not
	// bound the session itself, which lives until Close.
	execEstablishTimeout = 30 * time.Second
	// execResizeTimeout bounds a single resize round trip.
	execResizeTimeout = 5 * time.Second
	// execExitPollTimeout bounds how long ExitCode waits for a finishing process
	// before reporting the code it currently observes.
	execExitPollTimeout = 2 * time.Second
	// execExitPollInterval is the poll cadence inside that window.
	execExitPollInterval = 50 * time.Millisecond
	// execOutputLimit caps the bytes captured per stream by ExecCommand.
	execOutputLimit = 1 << 20
)

// ExecOptions configures an exec process inside a running container.
type ExecOptions struct {
	// Cmd is the command to run; empty means ["/bin/sh"].
	Cmd        []string
	TTY        bool
	Rows, Cols uint
	User       string
	WorkingDir string
	Env        []string
}

// ExecSession is a live exec process. Close releases the hijacked connection;
// ExitCode reads the process exit status from the daemon.
type ExecSession interface {
	ID() string
	Resize(rows, cols uint) error
	Close() error
	// ExitCode reports the exit status. While the process is still running it
	// polls briefly and then returns the code observed so far.
	ExitCode(ctx context.Context) (int, error)
}

// ExecResult is the captured outcome of a one-shot (non-TTY) command.
type ExecResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
}

// Exec creates and starts an exec process, returning the session plus a
// duplex byte stream wired to it.
//
// Fact correction versus the plan text: the Docker Engine API has no separate
// "start" call after attach. ContainerExecAttach POSTs /exec/{id}/start with a
// connection upgrade, so it *is* the start call. Calling ContainerExecStart
// afterwards would fail with "exec session already started". The hijacked
// connection is therefore created once, kept on the session (for resize and
// close) and exposed as the stream's write side.
//
// For TTY sessions the daemon emits a raw byte stream. For non-TTY sessions the
// stream is multiplexed, so it is demultiplexed here into one merged stream;
// ExecCommand is the API to use when stdout and stderr must stay separate.
func (c *sdkClient) Exec(ctx context.Context, containerID string, opts ExecOptions) (ExecSession, io.ReadWriteCloser, error) {
	cmd := opts.Cmd
	if len(cmd) == 0 {
		cmd = []string{defaultExecCmd}
	}

	createOpts := container.ExecOptions{
		User:         opts.User,
		Tty:          opts.TTY,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   opts.WorkingDir,
		Env:          opts.Env,
		Cmd:          cmd,
	}
	startOpts := container.ExecStartOptions{Tty: opts.TTY}
	if opts.TTY && opts.Rows > 0 && opts.Cols > 0 {
		size := [2]uint{opts.Rows, opts.Cols}
		createOpts.ConsoleSize = &size
		startOpts.ConsoleSize = &size
	}

	// The caller's context only bounds establishment: the session outlives it
	// and is torn down by Close, so a cancelled UI request cannot orphan or
	// prematurely kill a live shell.
	estCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execEstablishTimeout)
	defer cancel()

	created, err := c.sdk.ContainerExecCreate(estCtx, containerID, createOpts)
	if err != nil {
		return nil, nil, fmt.Errorf("create exec in container %s (%s): %w", containerID, c.endpoint, err)
	}

	resp, err := c.sdk.ContainerExecAttach(estCtx, created.ID, startOpts)
	if err != nil {
		return nil, nil, fmt.Errorf("attach exec %s in container %s (%s): %w", created.ID, containerID, c.endpoint, err)
	}

	session := &sdkExecSession{client: c, execID: created.ID, resp: resp}
	stream := &execStream{session: session, resp: resp}
	if opts.TTY {
		stream.reader = resp.Reader
	} else {
		pr, pw := io.Pipe()
		stream.pipeR = pr
		go func() {
			_, derr := stdcopy.StdCopy(pw, pw, resp.Reader)
			_ = pw.CloseWithError(derr)
		}()
		stream.reader = pr
	}
	return session, stream, nil
}

// ExecCommand runs a one-shot, non-TTY command and captures its output. stdin is
// not attached, mirroring `docker exec` without -i. Timeout/cancellation closes
// the hijacked connection so the read cannot block forever.
func (c *sdkClient) ExecCommand(ctx context.Context, containerID string, opts ExecOptions) (ExecResult, error) {
	cmd := opts.Cmd
	if len(cmd) == 0 {
		cmd = []string{defaultExecCmd}
	}

	created, err := c.sdk.ContainerExecCreate(ctx, containerID, container.ExecOptions{
		User:         opts.User,
		Tty:          false,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   opts.WorkingDir,
		Env:          opts.Env,
		Cmd:          cmd,
	})
	if err != nil {
		return ExecResult{}, fmt.Errorf("create exec in container %s (%s): %w", containerID, c.endpoint, err)
	}

	resp, err := c.sdk.ContainerExecAttach(ctx, created.ID, container.ExecStartOptions{})
	if err != nil {
		return ExecResult{}, fmt.Errorf("attach exec %s in container %s (%s): %w", created.ID, containerID, c.endpoint, err)
	}
	defer resp.Close()

	// Cancelling the caller's context must unblock the demultiplexer, which is
	// reading the hijacked socket rather than an HTTP body.
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			resp.Close()
		case <-watchDone:
		}
	}()

	var stdout, stderr limitedBuffer
	_, copyErr := stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
	close(watchDone)

	if copyErr != nil && ctx.Err() == nil {
		return ExecResult{}, fmt.Errorf("read exec output for container %s (%s): %w", containerID, c.endpoint, copyErr)
	}

	inspectCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	insp, err := c.sdk.ContainerExecInspect(inspectCtx, created.ID)
	if err != nil {
		return ExecResult{}, fmt.Errorf("inspect exec %s (%s): %w", created.ID, c.endpoint, err)
	}

	return ExecResult{
		ExitCode:  insp.ExitCode,
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.truncated || stderr.truncated,
	}, nil
}

// DefaultShellCandidates returns the shell probe order for a container. An
// absolute $SHELL from the caller's environment is tried first because users
// often export the shell they actually want, but a relative value is ignored:
// it would be resolved against root's PATH, not the caller's.
func DefaultShellCandidates(envShell string) []string {
	candidates := make([]string, 0, 6)
	if shell := strings.TrimSpace(envShell); path.IsAbs(shell) {
		candidates = append(candidates, shell)
	}
	candidates = append(candidates,
		"/bin/bash",
		"/bin/sh",
		"/usr/bin/bash",
		"/usr/bin/sh",
		"sh",
	)
	return candidates
}

// DetectShell probes candidates inside the container by running `<shell> -c true`
// and returns the first one that exists and exits 0. distroless images have no
// shell at all, so the error explains how to fall back.
func DetectShell(ctx context.Context, cli Client, containerID, envShell string) (string, error) {
	if cli == nil {
		return "", fmt.Errorf("docker client is nil")
	}
	var lastErr error
	for _, cand := range DefaultShellCandidates(envShell) {
		res, err := cli.ExecCommand(ctx, containerID, ExecOptions{Cmd: []string{cand, "-c", "true"}})
		if err != nil {
			// A missing binary surfaces as a start error on some daemons; keep
			// probing instead of failing the whole detection.
			lastErr = err
			continue
		}
		if res.ExitCode == 0 {
			return cand, nil
		}
		lastErr = fmt.Errorf("%s exited %d: %s", cand, res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no shell found")
	}
	return "", fmt.Errorf("容器 %s 内没有可用 shell（distroless？）: %w；请在命令输入中使用可执行文件，例如 /bin/busybox sh", containerID, lastErr)
}

// sdkExecSession owns the hijacked connection for one exec process.
type sdkExecSession struct {
	client *sdkClient
	execID string
	resp   types.HijackedResponse
	once   sync.Once
}

func (s *sdkExecSession) ID() string { return s.execID }

// Resize forwards a new console size to the daemon. It is a no-op for non-TTY
// sessions (the daemon rejects resizes there).
func (s *sdkExecSession) Resize(rows, cols uint) error {
	if rows == 0 || cols == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), execResizeTimeout)
	defer cancel()
	if err := s.client.sdk.ContainerExecResize(ctx, s.execID, container.ResizeOptions{Height: rows, Width: cols}); err != nil {
		return fmt.Errorf("resize exec %s (%s): %w", s.execID, s.client.endpoint, err)
	}
	return nil
}

// Close half-closes the write side (so the remote sees EOF) and then closes the
// connection. Both halves are idempotent.
func (s *sdkExecSession) Close() error {
	s.once.Do(func() {
		_ = s.resp.CloseWrite()
		s.resp.Close()
	})
	return nil
}

func (s *sdkExecSession) ExitCode(ctx context.Context) (int, error) {
	deadline := time.Now().Add(execExitPollTimeout)
	for {
		insp, err := s.client.sdk.ContainerExecInspect(ctx, s.execID)
		if err != nil {
			return -1, fmt.Errorf("inspect exec %s (%s): %w", s.execID, s.client.endpoint, err)
		}
		if !insp.Running || time.Now().After(deadline) {
			return insp.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return -1, ctx.Err()
		case <-time.After(execExitPollInterval):
		}
	}
}

// execStream is the duplex byte stream handed to the caller.
type execStream struct {
	session *sdkExecSession
	resp    types.HijackedResponse
	reader  io.Reader
	pipeR   *io.PipeReader
	once    sync.Once
}

func (s *execStream) Read(p []byte) (int, error) { return s.reader.Read(p) }

func (s *execStream) Write(p []byte) (int, error) {
	if s.resp.Conn == nil {
		return 0, io.ErrClosedPipe
	}
	return s.resp.Conn.Write(p)
}

// CloseWrite half-closes the write direction: the container sees EOF on stdin
// while its output keeps streaming until the process exits.
func (s *execStream) CloseWrite() error {
	if s.resp.Conn == nil {
		return nil
	}
	return s.resp.CloseWrite()
}

// Close tears down both the socket and the demultiplexer pipe, which unblocks a
// pending Read in the caller's copy goroutine.
func (s *execStream) Close() error {
	s.once.Do(func() {
		_ = s.session.Close()
		if s.pipeR != nil {
			_ = s.pipeR.Close()
		}
	})
	return nil
}

// limitedBuffer collects at most execOutputLimit bytes and reports truncation
// instead of growing without bound on a runaway command.
type limitedBuffer struct {
	buf       strings.Builder
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := execOutputLimit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
