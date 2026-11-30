package model

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Phase 4B: interactive exec.
//
// Terminal ownership rule (the same discipline as the Phase 0 privilege
// escalation): the TUI never reads or writes the terminal itself while a session
// is live. Bubble Tea is fully suspended through tea.Exec, so the raw-mode
// toggling, SIGWINCH handling and goroutine teardown all live in exec_runner.go
// and must complete before Run returns.

const (
	// execDetectTimeout bounds the shell probe. It runs several one-shot execs,
	// each of which is a real round trip to the daemon.
	execDetectTimeout = 20 * time.Second
	// execOneShotTimeout bounds a one-shot command run from the TUI.
	execOneShotTimeout = 5 * time.Minute
)

// DefaultExecDetachKeys is the detach key list used when config omits it. It is
// defined in the config package so the documented default and the loaded default
// cannot drift apart.
const DefaultExecDetachKeys = config.DefaultExecDetachKeys

// execForm is the command prompt opened by `e`. Enter on an empty line starts a
// probed interactive shell; several words run a one-shot command whose output is
// shown inside the TUI.
type execForm struct {
	open       bool
	input      textInputState
	inlineErr  string
	submitting bool
	container  dockerx.ContainerSummary
}

func (f *execForm) close() {
	f.open = false
	f.input.reset()
	f.inlineErr = ""
	f.submitting = false
	f.container = dockerx.ContainerSummary{}
}

// execSession tracks the live/previous handover so the UI can report what
// happened without keeping any reference to the connection.
type execSession struct {
	active        bool
	detached      bool
	containerID   string
	containerName string
	command       string
	exitCode      int
	lastErr       error
	// eventsWereOn records whether Docker event notifications were running
	// before the handover, so a user who turned them off does not get them
	// switched back on behind their back.
	eventsWereOn bool
}

// execShellReadyMsg carries the resolved shell, or the reason none was found.
type execShellReadyMsg struct {
	hostGen     uint64
	containerID string
	name        string
	argv        []string
	err         error
}

// execFinishedMsg reports the end of a handover (interactive or one-shot).
type execFinishedMsg struct {
	hostGen     uint64
	containerID string
	name        string
	command     string
	exitCode    int
	detached    bool
	err         error
	// One-shot capture.
	oneShot  bool
	stdout   string
	stderr   string
	truncate bool
}

// openExecPrompt opens the exec prompt for the selected container.
func (m App) openExecPrompt() (tea.Model, tea.Cmd) {
	if m.resource != resContainers {
		return m.toastModel(toastInfo, "仅容器支持 exec（Tab 切换到 Containers）")
	}
	c, ok := m.selectedContainer()
	if !ok {
		return m, nil
	}
	return m.openExecPromptFor(c)
}

// openExecPromptFor opens the prompt for an explicit container. The detail view
// uses it because its target is the inspected container, not the list cursor.
func (m App) openExecPromptFor(c dockerx.ContainerSummary) (tea.Model, tea.Cmd) {
	if c.State != "" && c.State != "running" {
		return m.toastModel(toastError, fmt.Sprintf("容器 %s 未运行，无法 exec", c.Name))
	}

	m.execForm.close()
	f := &m.execForm
	f.open = true
	f.container = c
	f.input = newTextInputState("/bin/sh 或留空自动探测", "命令: ")
	f.input.setWidth(m.width - 8)
	return m, f.input.focus()
}

func (m App) handleExecFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.execForm
	switch msg.String() {
	case "esc":
		f.close()
		return m, nil
	case "enter":
		if f.submitting {
			return m, nil
		}
		return m.submitExecForm()
	}
	cmd := f.input.update(msg)
	f.inlineErr = ""
	return m, cmd
}

func (m App) submitExecForm() (tea.Model, tea.Cmd) {
	f := &m.execForm
	c := f.container
	line := strings.TrimSpace(f.input.value())

	if line == "" {
		f.close()
		return m, execDetectShellCmdHost(m.client, m.hostGen, c)
	}

	argv := strings.Fields(line)
	if len(argv) == 0 {
		f.inlineErr = "命令不能为空"
		return m, nil
	}
	f.close()
	// One word = a program to run with a TTY (bash, top, psql...). Several words
	// = a one-shot command whose output is shown inside the TUI.
	if len(argv) == 1 {
		next := m
		cmd := next.handoverExec(c, argv, true)
		return next, cmd
	}
	return m, execOneShotCmdHost(m.client, m.hostGen, c, argv)
}

// execDetectShellCmdHost probes for a usable shell in the background.
func execDetectShellCmdHost(cli dockerx.Client, hostGen uint64, c dockerx.ContainerSummary) tea.Cmd {
	return func() tea.Msg {
		msg := execShellReadyMsg{hostGen: hostGen, containerID: c.ID, name: c.Name}
		if cli == nil {
			msg.err = fmt.Errorf("docker client is nil")
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), execDetectTimeout)
		defer cancel()
		shell, err := dockerx.DetectShell(ctx, cli, c.ID, hostShellEnv())
		if err != nil {
			msg.err = err
			return msg
		}
		msg.argv = []string{shell, "-i"}
		return msg
	}
}

// hostShellEnv reads the caller's $SHELL, which is offered as the first shell
// candidate. It is a seam so tests do not depend on the ambient environment.
var hostShellEnv = func() string { return os.Getenv("SHELL") }

func (m App) handleExecShellReady(msg execShellReadyMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	if msg.err != nil {
		return m.toastModel(toastError, fmt.Sprintf("无法进入容器 %s: %v", msg.name, msg.err))
	}
	c := dockerx.ContainerSummary{ID: msg.containerID, Name: msg.name, State: "running"}
	next := m
	cmd := next.handoverExec(c, msg.argv, true)
	return next, cmd
}

// handoverExec suspends the TUI and gives the terminal to an exec session.
// Streaming views are stopped first: a session can last hours, and a backlog
// replayed afterwards would only fight the repaint.
//
// The receiver is a pointer because the state changes (session flag, stopped
// streams) must survive the return: Update holds an addressable copy, so a value
// receiver would silently discard exactly the mutations the caller relies on.
func (m *App) handoverExec(c dockerx.ContainerSummary, argv []string, tty bool) tea.Cmd {
	if m.client == nil {
		return m.setToast(toastError, "无法进入容器: docker client is nil")
	}
	if m.exec.active {
		return m.setToast(toastError, "已有 exec 会话进行中")
	}

	// Snapshot before stopping: stopEventStream clears eventsStarted, so reading
	// it afterwards would always record "off" and never resume notifications.
	eventsWereOn := m.eventsStarted
	m.stopEventStream()
	m.detail.stopStreams()
	m.pull.stop()
	m.build.stop()

	command := strings.Join(argv, " ")
	m.exec.active = true
	m.exec.containerID = c.ID
	m.exec.containerName = c.Name
	m.exec.command = command
	m.exec.exitCode = 0
	m.exec.lastErr = nil
	m.exec.eventsWereOn = eventsWereOn

	runner := newExecRunner(execRunnerConfig{
		client:       m.client,
		containerID:  c.ID,
		argv:         argv,
		tty:          tty,
		detachKeys:   parseDetachKeys(m.cfg.ExecDetachKeys),
		fallbackRows: uint(m.height),
		fallbackCols: uint(m.width),
	})
	hostGen := m.hostGen
	name := c.Name
	id := c.ID

	return tea.Exec(runner, func(err error) tea.Msg {
		res := runner.result
		if err != nil && res.Err == nil {
			res.Err = err
		}
		return execFinishedMsg{
			hostGen:     hostGen,
			containerID: id,
			name:        name,
			command:     command,
			exitCode:    res.ExitCode,
			detached:    res.Detached,
			err:         res.Err,
		}
	})
}

// execOneShotCmdHost runs a command without a TTY and captures its output.
func execOneShotCmdHost(cli dockerx.Client, hostGen uint64, c dockerx.ContainerSummary, argv []string) tea.Cmd {
	return func() tea.Msg {
		msg := execFinishedMsg{
			hostGen:     hostGen,
			containerID: c.ID,
			name:        c.Name,
			command:     strings.Join(argv, " "),
			oneShot:     true,
		}
		if cli == nil {
			msg.err = fmt.Errorf("docker client is nil")
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), execOneShotTimeout)
		defer cancel()
		res, err := cli.ExecCommand(ctx, c.ID, dockerx.ExecOptions{Cmd: argv})
		if err != nil {
			msg.err = err
			return msg
		}
		msg.exitCode = res.ExitCode
		msg.stdout = res.Stdout
		msg.stderr = res.Stderr
		msg.truncate = res.Truncated
		return msg
	}
}

func (m App) handleExecFinished(msg execFinishedMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}

	m.exec.active = false
	m.exec.detached = msg.detached
	m.exec.exitCode = msg.exitCode
	m.exec.lastErr = msg.err

	// Resume event notifications only if they were on before the handover, and
	// refresh: the list is stale after an arbitrarily long session.
	cmds := make([]tea.Cmd, 0, 4)
	if m.exec.eventsWereOn {
		if cmd := m.startEventStream(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	m.refreshing = true
	cmds = append(cmds, m.fetchCurrentCmd())
	// A session can change the container's state (exit, crash, rootfs changes),
	// so a detail view for the same container is re-inspected rather than left
	// showing pre-session data.
	if m.view == viewDetail && m.detail.containerID == msg.containerID {
		m.detail.inspectLoading = true
		cmds = append(cmds, inspectContainerCmdHost(m.client, m.hostGen, msg.containerID))
	}

	switch {
	case msg.err != nil:
		cmds = append(cmds, m.setToast(toastError, fmt.Sprintf("容器 %s 的会话异常结束: %v", msg.name, msg.err)))
	case msg.oneShot:
		m.execOutput.openWith(msg.name, msg.command, msg.stdout, msg.stderr, msg.exitCode, msg.truncate,
			m.width, m.bodyAreaHeight(), m.theme)
		level := toastSuccess
		if msg.exitCode != 0 {
			level = toastError
		}
		cmds = append(cmds, m.setToast(level, fmt.Sprintf("命令结束（%s），退出码 %d", msg.command, msg.exitCode)))
	case msg.detached:
		cmds = append(cmds, m.setToast(toastInfo, fmt.Sprintf("已分离容器 %s 的会话", msg.name)))
	default:
		level := toastSuccess
		if msg.exitCode != 0 {
			level = toastError
		}
		cmds = append(cmds, m.setToast(level, fmt.Sprintf("容器 %s 会话结束，退出码 %d", msg.name, msg.exitCode)))
	}

	return m, tea.Batch(cmds...)
}

// parseDetachKeys maps a comma-separated key list to single bytes. Unknown keys
// are ignored, so a typo degrades to the built-in Ctrl+]/Esc default instead of
// leaving the user with no way out of a session.
func parseDetachKeys(raw string) []byte {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultExecDetachKeys
	}
	named := map[string]byte{
		"ctrl+]":  0x1d,
		"ctrl+^":  0x1e,
		"ctrl+\\": 0x1c,
		"esc":     0x1b,
	}
	out := make([]byte, 0, 3)
	seen := make(map[byte]struct{}, 3)
	for _, part := range strings.Split(raw, ",") {
		b, ok := named[strings.ToLower(strings.TrimSpace(part))]
		if !ok {
			continue
		}
		if _, dup := seen[b]; dup {
			continue
		}
		seen[b] = struct{}{}
		out = append(out, b)
	}
	if len(out) == 0 {
		return []byte{0x1d, 0x1b}
	}
	return out
}

// renderExecFormView renders the exec prompt as a centered overlay so it works
// from both the list view and the container detail view.
func (m App) renderExecFormView(width, height int) string {
	f := &m.execForm
	var b strings.Builder
	b.WriteString(m.theme.ConfirmTitle.Render("容器 exec: " + f.container.Name))
	b.WriteString("\n\n")
	b.WriteString(f.input.View())
	if f.inlineErr != "" {
		b.WriteString("\n")
		b.WriteString(m.theme.StatusError.Render(f.inlineErr))
	}
	b.WriteString("\n\n")
	b.WriteString(m.theme.Hint.Render("留空 Enter = 交互 shell"))
	b.WriteString("\n")
	b.WriteString(m.theme.Hint.Render(">1 个单词 = 一次性命令，输出回到 TUI 查看"))
	b.WriteString("\n")
	b.WriteString(m.theme.Hint.Render("Esc 取消   （会话内 Ctrl+] 或单独 Esc 分离）"))

	box := m.theme.ConfirmBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}
