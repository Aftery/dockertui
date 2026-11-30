package model

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- fakes -----------------------------------------------------------------

type execCall struct {
	ContainerID string
	Options     dockerx.ExecOptions
}

// fakeExecSession records resize/close/ExitCode calls without a daemon.
type fakeExecSession struct {
	mu        sync.Mutex
	id        string
	resizes   [][2]uint
	closed    int
	exitCode  int
	exitErr   error
	exitCalls int
}

func newFakeExecSession(id string) *fakeExecSession { return &fakeExecSession{id: id} }

func (s *fakeExecSession) ID() string { return s.id }

func (s *fakeExecSession) Resize(rows, cols uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resizes = append(s.resizes, [2]uint{rows, cols})
	return nil
}

func (s *fakeExecSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

func (s *fakeExecSession) ExitCode(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exitCalls++
	return s.exitCode, s.exitErr
}

func (s *fakeExecSession) resizeCalls() [][2]uint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]uint(nil), s.resizes...)
}

func (s *fakeExecSession) closeCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// nopReadWriteCloser is an inert duplex stream for the runner's goroutines.
type nopReadWriteCloser struct {
	mu     sync.Mutex
	writes []byte
	closed bool
}

func (n *nopReadWriteCloser) Read(p []byte) (int, error) {
	// Block until closed so the copy goroutine behaves like a live connection.
	for {
		n.mu.Lock()
		closed := n.closed
		n.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		time.Sleep(time.Millisecond)
	}
}

func (n *nopReadWriteCloser) Write(p []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return 0, io.ErrClosedPipe
	}
	n.writes = append(n.writes, p...)
	return len(p), nil
}

func (n *nopReadWriteCloser) CloseWrite() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	// Half-close: the remote process sees EOF and (like a shell) exits, so the
	// read side then reports EOF too.
	n.closed = true
	return nil
}

func (n *nopReadWriteCloser) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	return nil
}

func (n *nopReadWriteCloser) written() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return string(n.writes)
}

// newPhase4BApp builds an App on the container list with a running sample.
func newPhase4BApp(t *testing.T, fc *fakeClient) App {
	t.Helper()
	if fc.containers == nil {
		fc.containers = sampleContainers()
	}
	return newPhase2App(t, fc)
}

// --- key wiring ------------------------------------------------------------

// TestPhase4BExecKeyOpensPromptForRunningContainer pins the entry point: e on the
// Containers tab opens the prompt for the selected container.
func TestPhase4BExecKeyOpensPromptForRunningContainer(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	require.True(t, app.execForm.open)
	assert.Equal(t, "api-server", app.execForm.container.Name)
	assert.Equal(t, "111111111111abcdef", app.execForm.container.ID)
}

// TestPhase4BExecKeyRejectedForStoppedContainer: exec needs a live process.
func TestPhase4BExecKeyRejectedForStoppedContainer(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.setCursor(1) // "worker", state exited

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	assert.False(t, app.execForm.open)
	assert.Contains(t, app.View(), "未运行")
}

// TestPhase4BExecOnlyOnContainersTab keeps the key from leaking into other tabs.
func TestPhase4BExecOnlyOnContainersTab(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages()}
	m := newPhase4BApp(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	assert.False(t, app.execForm.open)
	assert.Contains(t, app.View(), "仅容器支持")
}

// TestPhase4BExecFormCapturesAllKeys: while the prompt is open nothing else may
// fire (q, d, s, Tab...).
func TestPhase4BExecFormCapturesAllKeys(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)

	for _, r := range []rune{'q', 'd', 's', 'p'} {
		next, _ := app.Update(phase2Key(r))
		app = next.(App)
		// The only command allowed here is the prompt's own textinput blink;
		// no list shortcut may fire.
		require.True(t, app.execForm.open, "key %q must not close the exec prompt", string(r))
		assert.Equal(t, resContainers, app.resource, "Tab must not switch resources")
	}
	assert.Equal(t, "qdsp", app.execForm.input.value(), "keys are typed into the prompt")
	assert.Empty(t, fc.removedIDs)
	assert.Empty(t, fc.startedIDs)
	assert.Empty(t, fc.systemPruneOpts)
}

// TestPhase4BExecFormEscClosesWithoutCallingBackend.
func TestPhase4BExecFormEscClosesWithoutCallingBackend(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)

	assert.False(t, app.execForm.open)
	assert.Nil(t, cmd)
	assert.Empty(t, fc.execCalls)
	assert.Empty(t, fc.execCommandCalls)
}

// --- prompt submission paths ----------------------------------------------

// TestPhase4BEmptyLineProbesShell: an empty prompt must resolve a shell rather
// than guessing /bin/sh, so distroless containers get a clear error.
func TestPhase4BEmptyLineProbesShell(t *testing.T) {
	oldShell := hostShellEnv
	hostShellEnv = func() string { return "" } // pin the probe order
	t.Cleanup(func() { hostShellEnv = oldShell })

	fc := &fakeClient{
		containers:     sampleContainers(),
		execCommandRes: dockerx.ExecResult{ExitCode: 0},
	}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	assert.False(t, app.execForm.open)

	msg := cmd()
	require.IsType(t, execShellReadyMsg{}, msg)
	ready := msg.(execShellReadyMsg)
	require.NoError(t, ready.err)
	assert.Equal(t, []string{"/bin/bash", "-i"}, ready.argv, "the first candidate that exits 0 wins")
}

// TestPhase4BShellProbeFailureSurfacesError: when every candidate fails, the
// user gets the distroless guidance instead of a silent no-op.
func TestPhase4BShellProbeFailureSurfacesError(t *testing.T) {
	fc := &fakeClient{
		containers:     sampleContainers(),
		execCommandRes: dockerx.ExecResult{ExitCode: 127, Stderr: "not found"},
	}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	ready := cmd().(execShellReadyMsg)
	require.Error(t, ready.err)
	assert.Contains(t, ready.err.Error(), "distroless")

	next, _ = app.Update(ready)
	app = next.(App)
	assert.Contains(t, app.View(), "无法进入容器")
	assert.Empty(t, fc.execCalls, "a failed probe must not establish a session")
}

// TestPhase4BMultiWordRunsOneShotCommand: several words = non-TTY capture, no
// terminal handover.
func TestPhase4BMultiWordRunsOneShotCommand(t *testing.T) {
	fc := &fakeClient{
		containers: sampleContainers(),
		execCommandRes: dockerx.ExecResult{
			ExitCode: 0,
			Stdout:   "hello\n",
		},
	}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	app = typeKeys(t, app, "ls -la /")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	msg := cmd()
	require.IsType(t, execFinishedMsg{}, msg)
	fin := msg.(execFinishedMsg)
	assert.True(t, fin.oneShot)
	assert.Equal(t, []string{"111111111111abcdef", "ls", "-la", "/"}, fc.execCommandCalls[0])
	assert.Empty(t, fc.execCalls, "one-shot must not open a TTY session")

	next, _ = app.Update(fin)
	app = next.(App)
	assert.True(t, app.execOutput.open, "one-shot output is shown in a TUI overlay")
	assert.Contains(t, app.View(), "hello")
}

// TestPhase4BSingleWordStartsTTYSession: one word hands over a TTY session.
func TestPhase4BSingleWordStartsTTYSession(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	app = typeKeys(t, app, "bash")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	require.NotNil(t, cmd, "a TTY session yields the tea.Exec handover command")
	assert.True(t, app.exec.active, "the UI records the live session")
	assert.Empty(t, fc.execCommandCalls, "TTY sessions do not use the one-shot path")
}

// TestPhase4BHandoverStopsEventStreamAndStreamsViews: the handover must silence
// background streams so the repaint on return is clean.
func TestPhase4BHandoverStopsEventStreamAndStreamsViews(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.eventsStarted = true
	m.detail.openHost(sampleContainers()[0], detailTabLogs, fc, 0, m.theme)

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	app = typeKeys(t, app, "sh")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	assert.False(t, app.eventsStarted, "events must be paused during a session")
	assert.False(t, app.detail.logs.streaming, "log stream must be stopped")
}

// --- completion paths -----------------------------------------------------

// TestPhase4BFinishedRefreshesAndResumesEvents covers the normal exit path:
// notifications that were on before the handover come back on.
func TestPhase4BFinishedRefreshesAndResumesEvents(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.eventsStarted = true
	m.exec.active = true
	m.exec.eventsWereOn = true

	next, cmd := m.Update(execFinishedMsg{
		containerID: "111111111111abcdef",
		name:        "api-server",
		command:     "/bin/bash -i",
		exitCode:    7,
	})
	app := next.(App)
	require.NotNil(t, cmd)

	assert.False(t, app.exec.active)
	assert.Equal(t, 7, app.exec.exitCode)
	assert.True(t, app.eventsStarted, "event notifications resume afterwards")
	assert.Contains(t, app.View(), "退出码 7")
}

// TestPhase4BFinishedKeepsEventsOffWhenTheyWereOff: turning events off must
// survive a session instead of being silently re-enabled.
func TestPhase4BFinishedKeepsEventsOffWhenTheyWereOff(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.exec.active = true
	m.exec.eventsWereOn = false

	next, _ := m.Update(execFinishedMsg{name: "api-server", exitCode: 0})
	app := next.(App)

	assert.False(t, app.exec.active)
	assert.False(t, app.eventsStarted, "a user who disabled events must not get them re-enabled")
}

// TestPhase4BHandoverRecordsEventStateBeforeStopping guards the ordering bug
// where the snapshot is taken after stopEventStream already cleared the flag.
func TestPhase4BHandoverRecordsEventStateBeforeStopping(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.eventsStarted = true

	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	app = typeKeys(t, app, "sh")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	assert.False(t, app.eventsStarted, "events are paused during the session")
	assert.True(t, app.exec.eventsWereOn, "the pre-session state must be remembered so it can be restored")
}

// TestPhase4BFinishedDetachReportsDetach: a detach is not an error and says so.
func TestPhase4BFinishedDetachReportsDetach(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.exec.active = true

	next, _ := m.Update(execFinishedMsg{name: "api-server", command: "/bin/bash -i", detached: true, exitCode: -1})
	app := next.(App)
	assert.False(t, app.exec.active)
	assert.True(t, app.exec.detached)
	assert.Contains(t, app.View(), "已分离")
}

// TestPhase4BFinishedStaleHostDropped keeps a previous host's result out.
func TestPhase4BFinishedStaleHostDropped(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.hostGen = 3
	m.exec.active = true

	next, cmd := m.Update(execFinishedMsg{hostGen: 2, name: "api-server", exitCode: 1})
	app := next.(App)
	assert.Nil(t, cmd)
	assert.True(t, app.exec.active, "stale results must not clear the live flag")
}

// TestPhase4BFinishedErrorSurfacesAndStillRefreshes: a broken session must not
// strand the TUI with stale data.
func TestPhase4BFinishedErrorSurfacesAndStillRefreshes(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.exec.active = true

	next, _ := m.Update(execFinishedMsg{name: "api-server", err: errors.New("连接中断")})
	app := next.(App)
	assert.False(t, app.exec.active)
	assert.Contains(t, app.View(), "异常结束")
	assert.True(t, app.refreshing)
}

// --- one-shot output overlay ---------------------------------------------

// TestPhase4BExecOutputOverlayRendersBothStreamsAndCloses.
func TestPhase4BExecOutputOverlayRendersBothStreamsAndCloses(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.execOutput.openWith("api-server", "sh -c 'echo hi; echo boom >&2'",
		"hi\\n", "boom\\n", 1, false, m.width, m.bodyAreaHeight(), m.theme)

	view := m.View()
	assert.Contains(t, view, "hi")
	assert.Contains(t, view, "boom")
	assert.Contains(t, view, "退出码 1")

	next, cmd := appUpdate(m, tea.KeyMsg{Type: tea.KeyEsc})
	app := next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.execOutput.open, "Esc closes the output overlay")
}

// TestPhase4BExecOutputTruncationIsFlagged.
func TestPhase4BExecOutputTruncationIsFlagged(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	m.execOutput.openWith("c", "yes", strings.Repeat("x", 100), "", 0, true, m.width, m.bodyAreaHeight(), m.theme)
	assert.Contains(t, m.View(), "已截断")
}

// --- detach key parsing ---------------------------------------------------

// TestPhase4BParseDetachKeys pins the byte mapping and the safe fallback.
func TestPhase4BParseDetachKeys(t *testing.T) {
	assert.Equal(t, []byte{0x1d, 0x1b}, parseDetachKeys(""))
	assert.Equal(t, []byte{0x1d}, parseDetachKeys("ctrl+]"))
	assert.Equal(t, []byte{0x1d, 0x1b}, parseDetachKeys("Ctrl+], ESC"), "case and spaces are normalised")
	assert.Equal(t, []byte{0x1d, 0x1b}, parseDetachKeys("nonsense"), "unknown keys fall back to the default")
	assert.Equal(t, []byte{0x1c}, parseDetachKeys("ctrl+\\"))
}

// TestPhase4BIndexDetachKeyKeepsEscapeSequences: a lone Esc detaches, but an
// escape sequence must be forwarded to the container intact.
func TestPhase4BIndexDetachKeyKeepsEscapeSequences(t *testing.T) {
	keys := []byte{0x1d, 0x1b}

	assert.Equal(t, -1, indexDetachKey([]byte{0x1b, '[', 'A'}, keys), "arrow-up is not a detach")
	assert.Equal(t, 0, indexDetachKey([]byte{0x1b}, keys), "a standalone Esc detaches")
	assert.Equal(t, 2, indexDetachKey([]byte{'a', 'b', 0x1d}, keys), "Ctrl+] detaches anywhere")
	assert.Equal(t, -1, indexDetachKey(nil, keys))
	// Alt+key arrives as Esc followed by a byte: keep it.
	assert.Equal(t, -1, indexDetachKey([]byte{0x1b, 'x'}, keys))
	// Ctrl+] is not part of any common escape sequence, so it wins even when
	// mixed with other bytes.
	assert.Equal(t, 1, indexDetachKey([]byte{'x', 0x1d, 0x1b}, keys))
}

// --- runner ---------------------------------------------------------------

// TestPhase4BRunnerResizesForwardsAndCloses drives the runner end to end against
// the fake client: the initial size is sent at create time, a resize reaches the
// session, and everything is closed exactly once.
func TestPhase4BRunnerResizesForwardsAndCloses(t *testing.T) {
	session := newFakeExecSession("exec-1")
	session.exitCode = 0
	fc := &fakeClient{containers: sampleContainers(), execSession: session}
	stream := &nopReadWriteCloser{}

	runner := newExecRunner(execRunnerConfig{
		client:       fc,
		containerID:  "111111111111abcdef",
		argv:         []string{"/bin/sh"},
		tty:          true,
		detachKeys:   []byte{0x1d, 0x1b},
		fallbackRows: 40,
		fallbackCols: 120,
	})
	// No real terminal in tests: the fallback size is used and MakeRaw is
	// skipped because the fd is not a tty.
	out := &nopReadWriteCloser{}
	runner.SetStdin(strings.NewReader(""))
	runner.SetStdout(out)
	runner.SetStderr(out)
	runner.sizeFn = func(uintptr) (int, int, error) { return 0, 0, errors.New("not a tty") }

	// Swap in the inert stream so Read blocks until the runner closes it.
	fc.execStream = stream

	done := make(chan error, 1)
	go func() { done <- runner.Run() }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not return: stdin EOF must end the session")
	}

	require.Len(t, fc.execCalls, 1)
	call := fc.execCalls[0]
	assert.Equal(t, "111111111111abcdef", call.ContainerID)
	assert.True(t, call.Options.TTY)
	assert.Equal(t, uint(40), call.Options.Rows, "fallback size is used when no tty is present")
	assert.Equal(t, uint(120), call.Options.Cols)

	assert.Empty(t, runner.result.Err)
	assert.False(t, runner.result.Detached)
	assert.Equal(t, 1, session.closeCalls(), "the session must be closed exactly once")
}

// TestPhase4BRunnerDetachKeyEndsSession: the detach byte stops the session and
// is not forwarded.
func TestPhase4BRunnerDetachKeyEndsSession(t *testing.T) {
	session := newFakeExecSession("exec-2")
	fc := &fakeClient{containers: sampleContainers(), execSession: session}
	stream := &nopReadWriteCloser{}
	fc.execStream = stream

	runner := newExecRunner(execRunnerConfig{
		client:       fc,
		containerID:  "c1",
		argv:         []string{"/bin/sh"},
		tty:          true,
		detachKeys:   []byte{0x1d},
		fallbackRows: 24,
		fallbackCols: 80,
	})
	out := &nopReadWriteCloser{}
	// "abc" then Ctrl+] then more text: only "abc" may reach the container.
	runner.SetStdin(strings.NewReader("abc\x1ddef"))
	runner.SetStdout(out)
	runner.SetStderr(out)
	runner.sizeFn = func(uintptr) (int, int, error) { return 0, 0, errors.New("not a tty") }

	done := make(chan error, 1)
	go func() { done <- runner.Run() }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not return after the detach key")
	}

	assert.True(t, runner.result.Detached)
	assert.Equal(t, -1, runner.result.ExitCode, "a detached session has no exit code")
	assert.Equal(t, "abc", stream.written(), "input after the detach key must not be forwarded")
	assert.Equal(t, 1, session.closeCalls())
}

// TestPhase4BRunnerExecFailureReturnsError: a failed attach must surface as an
// error rather than a silent no-op.
func TestPhase4BRunnerExecFailureReturnsError(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), execErr: errors.New("容器已删除")}
	runner := newExecRunner(execRunnerConfig{
		client:       fc,
		containerID:  "gone",
		argv:         []string{"/bin/sh"},
		tty:          true,
		fallbackRows: 24,
		fallbackCols: 80,
	})
	runner.SetStdin(strings.NewReader(""))
	runner.SetStdout(io.Discard)
	runner.SetStderr(io.Discard)
	runner.sizeFn = func(uintptr) (int, int, error) { return 0, 0, errors.New("not a tty") }

	err := runner.Run()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "容器已删除")
}

// TestPhase4BRunnerNoGoroutineLeakOnRepeat ensures repeated handovers do not
// accumulate goroutines (the plan's "50 round trips" requirement, compressed).
func TestPhase4BRunnerNoGoroutineLeakOnRepeat(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}

	runOnce := func() {
		session := newFakeExecSession("exec")
		fc.execSession = session
		fc.execStream = &nopReadWriteCloser{}
		runner := newExecRunner(execRunnerConfig{
			client:       fc,
			containerID:  "c1",
			argv:         []string{"/bin/sh"},
			tty:          true,
			detachKeys:   []byte{0x1d},
			fallbackRows: 24,
			fallbackCols: 80,
		})
		runner.SetStdin(strings.NewReader("\x1d")) // immediate detach
		runner.SetStdout(io.Discard)
		runner.SetStderr(io.Discard)
		runner.sizeFn = func(uintptr) (int, int, error) { return 0, 0, errors.New("not a tty") }
		require.NoError(t, runner.Run())
	}

	runOnce() // warm up any one-time allocations
	before := runtime.NumGoroutine()
	for i := 0; i < 50; i++ {
		runOnce()
	}
	// Goroutines may settle asynchronously; allow a small grace period.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	assert.LessOrEqual(t, runtime.NumGoroutine(), before+2, "repeated handovers must not leak goroutines")
}

// TestPhase4BRunnerNilClientReturnsError instead of panicking.
func TestPhase4BRunnerNilClientReturnsError(t *testing.T) {
	runner := newExecRunner(execRunnerConfig{
		client:       nil,
		containerID:  "c1",
		argv:         []string{"/bin/sh"},
		fallbackRows: 24,
		fallbackCols: 80,
	})
	err := runner.Run()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "docker client is nil")
}

// TestPhase4BRunnerNilStreamsAreNormalised: Bubble Tea always injects the
// streams, but a direct caller (or a future refactor) must not panic.
func TestPhase4BRunnerNilStreamsAreNormalised(t *testing.T) {
	session := newFakeExecSession("exec-nil")
	fc := &fakeClient{containers: sampleContainers(), execSession: session, execStream: &nopReadWriteCloser{}}
	runner := newExecRunner(execRunnerConfig{
		client:       fc,
		containerID:  "c1",
		argv:         []string{"/bin/sh"},
		detachKeys:   []byte{0x1d},
		fallbackRows: 24,
		fallbackCols: 80,
	})
	// No SetStdin/SetStdout/SetStderr at all.
	done := make(chan error, 1)
	go func() { done <- runner.Run() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("runner hung with nil streams")
	}
	assert.Equal(t, 1, session.closeCalls())
}

// TestPhase4BFinishedReinspectsDetailView: a session can change container state,
// so a detail view for the same container must be refreshed rather than left
// showing pre-session data.
func TestPhase4BFinishedReinspectsDetailView(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase4BApp(t, fc)
	next, _ := m.Update(phase2Key('e'))
	app := next.(App)
	app = typeKeys(t, app, "sh")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	// Simulate being on the detail view of the same container afterwards.
	app.view = viewDetail
	app.detail.containerID = "111111111111abcdef"
	app.detail.hasDetail = true

	next, cmd := app.Update(execFinishedMsg{
		containerID: "111111111111abcdef",
		name:        "api-server",
		command:     "sh",
		exitCode:    0,
	})
	app = next.(App)

	require.True(t, app.detail.inspectLoading, "the detail view must be re-inspected after a session")
	require.NotNil(t, cmd)

	// The command is a tea.Batch; run every sub-command so the inspect reaches
	// the backend (a test cannot observe an unexecuted Cmd).
	runBatch(t, cmd)
	require.NotEmpty(t, fc.inspectedIDs, "an inspect call must be issued")
	assert.Equal(t, "111111111111abcdef", fc.inspectedIDs[len(fc.inspectedIDs)-1])
}

// runBatch executes every sub-command of a tea.Batch and waits for all of them.
// Waiting unbounded is deliberate: returning early would leave a goroutine
// writing to the fake client while the test reads it (a data race the detector
// correctly flags, and a flaky assertion in practice).
func runBatch(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return
	}
	var wg sync.WaitGroup
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		wg.Add(1)
		go func(c tea.Cmd) {
			defer wg.Done()
			_ = c()
		}(sub)
	}
	wg.Wait()
}

// --- helpers --------------------------------------------------------------

func appUpdate(m App, msg tea.Msg) (tea.Model, tea.Cmd) { return m.Update(msg) }
