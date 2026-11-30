package model

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/compose"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// composeListTimeout bounds one services + ps round trip. compose.List has its
// own per-command timeouts; this is only the outer guard.
const composeListTimeout = 30 * time.Second

// composeLister is the injectable seam for listing a project's services.
type composeLister func(context.Context, compose.Host, compose.Project) ([]compose.Service, error)

// composeRunFunc dispatches one compose action (up/down) through tea.Exec.
type composeRunFunc func(compose.Host, compose.Project, string) tea.Cmd

// composeView is the full-screen compose project overlay. It owns ALL keys
// while open, so no list shortcut can fire underneath it.
type composeView struct {
	open     bool
	loading  bool
	project  compose.Project
	services []compose.Service
	cursor   int
	offset   int
	err      string
	gen      uint64
	hostGen  uint64
}

// composeListMsg reports the outcome of a services+ps query. A stale result is
// dropped by comparing hostGen (when non-zero) and gen.
type composeListMsg struct {
	hostGen  uint64
	gen      uint64
	project  compose.Project
	services []compose.Service
	err      error
}

// composeDoneMsg reports the end of a suspended compose command.
type composeDoneMsg struct {
	gen       uint64
	action    string
	project   compose.Project
	stdout    string
	stderr    string
	exitCode  int
	truncated bool
	err       error
}

// close hides the overlay and invalidates in-flight list results.
func (v *composeView) close() {
	v.gen++
	v.open = false
	v.loading = false
	v.project = compose.Project{}
	v.services = nil
	v.cursor = 0
	v.offset = 0
	v.err = ""
	v.hostGen = 0
}

// composeHost maps the active host config onto the arguments the compose CLI
// needs. An empty URL leaves the docker CLI's default resolution untouched.
func (m App) composeHost() compose.Host {
	return compose.Host{
		Endpoint: m.host.URL,
		TLS:      m.host.TLS,
		CACert:   m.host.TLSCA,
		Cert:     m.host.TLSCert,
		Key:      m.host.TLSKey,
	}
}

// detectComposeProject locates the project from the startup directory and the
// optional compose_file override. It is shared by the initial open and by r,
// which retries detection after a failure.
func (m App) detectComposeProject() (compose.Project, error) {
	startDir, err := m.composeStartDir()
	if err != nil {
		return compose.Project{}, fmt.Errorf("无法定位当前目录: %v", err)
	}
	return compose.Detect(startDir, m.cfg.ComposeFile)
}

// openComposeView detects the project synchronously, then loads its services
// asynchronously. Detection failure is shown inside the overlay without a
// command, so the user can retry with r after creating a compose file or
// configure compose_file.
func (m App) openComposeView() (tea.Model, tea.Cmd) {
	m.compose.open = true
	m.compose.loading = false
	m.compose.services = nil
	m.compose.cursor = 0
	m.compose.offset = 0
	m.compose.err = ""

	project, err := m.detectComposeProject()
	if err != nil {
		m.compose.project = compose.Project{}
		m.compose.err = err.Error()
		return m, nil
	}

	m.compose.project = project
	m.compose.loading = true
	m.compose.gen++
	m.compose.hostGen = m.hostGen
	return m, m.composeListCmd()
}

// refreshComposeView reloads the service list. When detection previously
// failed there is no project to query, so it re-runs detection first; a second
// failure keeps the guidance visible and starts no command.
func (m App) refreshComposeView() (tea.Model, tea.Cmd) {
	if m.compose.project.File == "" {
		project, err := m.detectComposeProject()
		if err != nil {
			m.compose.project = compose.Project{}
			m.compose.err = err.Error()
			m.compose.loading = false
			return m, nil
		}
		m.compose.project = project
	}

	m.compose.loading = true
	m.compose.err = ""
	m.compose.gen++
	m.compose.hostGen = m.hostGen
	return m, m.composeListCmd()
}

// composeDispatch runs one compose action. Tests inject composeExec; production
// leaves it nil and dispatches through composeRunCmd so the done message carries
// the model's current generation.
func (m App) composeDispatch(host compose.Host, project compose.Project, action string) tea.Cmd {
	if m.composeExec != nil {
		return m.composeExec(host, project, action)
	}
	return m.composeRunCmd(host, project, action)
}

// composeListCmd queries the project's service names and their state.
func (m App) composeListCmd() tea.Cmd {
	lister := m.composeList
	host := m.composeHost()
	project := m.compose.project
	gen := m.compose.gen
	hostGen := m.hostGen
	return func() tea.Msg {
		if lister == nil {
			return composeListMsg{hostGen: hostGen, gen: gen, project: project,
				err: fmt.Errorf("compose lister is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), composeListTimeout)
		defer cancel()
		services, err := lister(ctx, host, project)
		return composeListMsg{hostGen: hostGen, gen: gen, project: project, services: services, err: err}
	}
}

// handleComposeKey captures every key while the compose overlay is open.
func (m App) handleComposeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back) || msg.String() == "q":
		m.compose.close()
		return m, nil

	case msg.String() == "u":
		// No detected project means there is nothing safe to act on.
		if m.compose.project.File == "" {
			return m, nil
		}
		return m, m.composeDispatch(m.composeHost(), m.compose.project, "up")

	case msg.String() == "d":
		if m.compose.project.File == "" {
			return m, nil
		}
		m.confirm.openComposeDown(m.compose.project)
		return m, nil

	case msg.String() == "r":
		return m.refreshComposeView()

	case key.Matches(msg, m.keys.Up):
		m.composeMoveCursor(-1)
		return m, nil
	case key.Matches(msg, m.keys.Down):
		m.composeMoveCursor(1)
		return m, nil
	case key.Matches(msg, m.keys.Top):
		m.composeSetCursor(0)
		return m, nil
	case key.Matches(msg, m.keys.Bottom):
		if n := len(m.compose.services); n > 0 {
			m.composeSetCursor(n - 1)
		}
		return m, nil
	case key.Matches(msg, m.keys.PageUp):
		m.composeMoveCursor(-m.composeRowBudget())
		return m, nil
	case key.Matches(msg, m.keys.PageDown):
		m.composeMoveCursor(m.composeRowBudget())
		return m, nil
	}
	// Every other key is swallowed: the overlay owns the keyboard.
	return m, nil
}

// handleComposeList applies a list result unless its generation is stale.
func (m App) handleComposeList(msg composeListMsg) (tea.Model, tea.Cmd) {
	if (msg.hostGen != 0 && msg.hostGen != m.hostGen) || msg.gen != m.compose.gen {
		return m, nil
	}
	m.compose.loading = false
	if msg.err != nil {
		m.compose.err = msg.err.Error()
		m.compose.services = nil
		m.composeClampCursor()
		return m, nil
	}
	m.compose.err = ""
	m.compose.services = msg.services
	m.composeClampCursor()
	return m, nil
}

// handleComposeDone refreshes the services and reports the command outcome. A
// failure also opens the read-only output overlay.
func (m App) handleComposeDone(msg composeDoneMsg) (tea.Model, tea.Cmd) {
	// The overlay may have been closed while the suspended command ran.
	if !m.compose.open {
		return m, nil
	}
	// gen 0 means an injected test runner did not record a generation; a real
	// dispatched command always carries the model's generation.
	if msg.gen != 0 && msg.gen != m.compose.gen {
		return m, nil
	}

	// Bump the generation before scheduling the refresh so list results that
	// were already in flight before the command finish are dropped.
	m.compose.gen++
	m.compose.loading = true
	m.compose.err = ""
	refresh := m.composeListCmd()

	if msg.err != nil {
		m.execOutput.openCompose(composeCommandLabel(msg.action), msg.stdout, msg.stderr,
			msg.exitCode, msg.truncated, m.width, m.bodyAreaHeight(), m.theme)
		toastCmd := m.setToast(toastError, fmt.Sprintf("compose %s 失败: %v", msg.action, msg.err))
		return m, tea.Batch(refresh, toastCmd)
	}

	toastCmd := m.setToast(toastSuccess, fmt.Sprintf("compose %s 完成", msg.action))
	return m, tea.Batch(refresh, toastCmd)
}

// composeCommandLabel is the command line shown in the output overlay.
func composeCommandLabel(action string) string {
	if action == "up" {
		return "docker compose up -d"
	}
	return "docker compose " + action
}

// composeRunCmd is the default composeExec implementation: it builds the CLI
// arguments, runs the command under tea.Exec, and reports the captured tail.
// composeActionArgs returns the full argv for one compose action, including the
// docker executable that composeRunner runs. UpArgs/DownArgs return only the
// docker arguments, so the executable is prepended here.
func composeActionArgs(host compose.Host, project compose.Project, action string) ([]string, error) {
	var args []string
	switch action {
	case "up":
		args = compose.UpArgs(host, project)
	case "down":
		args = compose.DownArgs(host, project)
	default:
		return nil, fmt.Errorf("unknown compose action %q", action)
	}
	return append([]string{"docker"}, args...), nil
}

func (m App) composeRunCmd(host compose.Host, project compose.Project, action string) tea.Cmd {
	args, err := composeActionArgs(host, project, action)
	if err != nil {
		return func() tea.Msg {
			return composeDoneMsg{action: action, project: project, exitCode: -1, err: err}
		}
	}

	runner := newComposeRunner(args, nil)
	gen := m.compose.gen
	return tea.Exec(runner, func(err error) tea.Msg {
		// The runner has fully exited by the time this callback runs, so its
		// accessors hold the complete tail.
		return composeDoneMsg{
			gen:       gen,
			action:    action,
			project:   project,
			stdout:    runner.stdoutString(),
			stderr:    runner.stderrString(),
			exitCode:  runner.exitCode(),
			truncated: runner.stdoutTruncated() || runner.stderrTruncated(),
			err:       err,
		}
	})
}

// --- cursor helpers ---------------------------------------------------------

// composeRowBudget is how many service rows fit in the overlay body.
func (m *App) composeRowBudget() int {
	rows := m.bodyAreaHeight() - 3 // title, table header, footer
	if rows < 1 {
		return 1
	}
	return rows
}

func (m *App) composeSetCursor(v int) {
	m.compose.cursor = v
	m.composeClampCursor()
}

func (m *App) composeMoveCursor(delta int) {
	if len(m.compose.services) == 0 {
		m.compose.cursor = 0
		m.compose.offset = 0
		return
	}
	m.compose.cursor += delta
	m.composeClampCursor()
}

func (m *App) composeClampCursor() {
	n := len(m.compose.services)
	if n == 0 {
		m.compose.cursor = 0
		m.compose.offset = 0
		return
	}
	if m.compose.cursor < 0 {
		m.compose.cursor = 0
	}
	if m.compose.cursor >= n {
		m.compose.cursor = n - 1
	}
	rows := m.composeRowBudget()
	if m.compose.cursor < m.compose.offset {
		m.compose.offset = m.compose.cursor
	}
	if m.compose.cursor >= m.compose.offset+rows {
		m.compose.offset = m.compose.cursor - rows + 1
	}
	maxOffset := n - rows
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.compose.offset > maxOffset {
		m.compose.offset = maxOffset
	}
	if m.compose.offset < 0 {
		m.compose.offset = 0
	}
}

// --- rendering --------------------------------------------------------------

func composeServiceState(s compose.Service) string {
	if s.State == "" {
		return "未启动"
	}
	return s.State
}

func composeHeaderLine() string {
	return ui.PadDisplay("状态", 8) + " " +
		ui.PadDisplay("服务", 16) + " " +
		ui.PadDisplay("镜像", 24) + " 端口"
}

func composeServiceLine(s compose.Service) string {
	image := s.Image
	if image == "" {
		image = "-"
	}
	return ui.PadDisplay(ui.TruncateDisplay(composeServiceState(s), 8), 8) + " " +
		ui.PadDisplay(ui.TruncateDisplay(s.Name, 16), 16) + " " +
		ui.PadDisplay(ui.TruncateDisplay(image, 24), 24) + " " + s.Ports
}

// View renders the compose overlay.
func (v composeView) View(width, height int, theme ui.Theme) string {
	var b strings.Builder

	title := "Compose  " + v.project.Dir
	if v.project.File != "" {
		title = fmt.Sprintf("Compose  %s  (%s)", v.project.Dir, filepath.Base(v.project.File))
	}
	b.WriteString(theme.DetailSection.Render(title))
	b.WriteString("\n")

	if v.err != "" {
		b.WriteString(theme.StatusError.Render(v.err))
		b.WriteString("\n")
	}
	if v.loading {
		b.WriteString(theme.Hint.Render("正在读取 Compose 项目..."))
		b.WriteString("\n")
	}

	switch {
	case len(v.services) == 0 && !v.loading && v.err == "":
		b.WriteString(theme.Hint.Render("未发现服务"))
		b.WriteString("\n")
	case len(v.services) > 0:
		b.WriteString(theme.TableHeader.Render(composeHeaderLine()))
		b.WriteString("\n")
		rows := height - 3 // title, table header, footer
		if rows < 1 {
			rows = 1
		}
		end := v.offset + rows
		if end > len(v.services) {
			end = len(v.services)
		}
		start := v.offset
		if start > len(v.services) {
			start = len(v.services)
		}
		for i := start; i < end; i++ {
			line := composeServiceLine(v.services[i])
			if i == v.cursor {
				line = theme.SelectedRow.Render(line)
			}
			b.WriteString(line)
			b.WriteString("\n")
		}
	}

	b.WriteString(theme.Hint.Render("j/k:移动  u:up  d:down  r:刷新  Esc:返回"))
	return b.String()
}
