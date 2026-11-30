package model

import (
	"fmt"
	"strings"

	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// execOutput is the read-only overlay showing a one-shot command's captured
// output. It reuses the log rendering discipline: bounded buffer, explicit
// stderr marking, and an exit-code footer.
type execOutput struct {
	open      bool
	title     string
	heading   string
	command   string
	stdout    string
	stderr    string
	exitCode  int
	truncated bool
	viewport  viewport.Model
	width     int
	height    int
}

func (o *execOutput) close() {
	o.open = false
	o.title = ""
	o.heading = ""
	o.command = ""
	o.stdout = ""
	o.stderr = ""
	o.exitCode = 0
	o.truncated = false
}

// open shows the captured output, keeping stdout and stderr visually distinct.
func (o *execOutput) openWith(name, command, stdout, stderr string, exitCode int, truncated bool, width, height int, theme ui.Theme) {
	o.open = true
	o.title = name
	o.heading = ""
	o.command = command
	o.stdout = stdout
	o.stderr = stderr
	o.exitCode = exitCode
	o.truncated = truncated
	o.setSize(width, height)
	o.viewport.GotoTop()
	o.syncContent(theme)
}

// openCompose shows the captured output of a docker compose command. It shares
// the container one-shot rendering but uses a compose-specific heading.
func (o *execOutput) openCompose(command, stdout, stderr string, exitCode int, truncated bool, width, height int, theme ui.Theme) {
	o.openWith(command, command, stdout, stderr, exitCode, truncated, width, height, theme)
	o.heading = "Compose 命令输出"
}

func (o *execOutput) setSize(width, height int) {
	o.width = width
	o.height = height
	o.viewport.Width = maxInt(1, width)
	o.viewport.Height = maxInt(1, height-4)
}

// syncContent renders stdout then a clearly delimited stderr block.
func (o *execOutput) syncContent(theme ui.Theme) {
	var b strings.Builder
	if strings.TrimSpace(o.stdout) == "" {
		b.WriteString(theme.Hint.Render("（stdout 为空）"))
	} else {
		b.WriteString(o.stdout)
	}
	if strings.TrimSpace(o.stderr) != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(theme.DetailSection.Render("--- stderr ---"))
		b.WriteString("\n")
		b.WriteString(theme.LogStderr.Render(o.stderr))
	}
	o.viewport.SetContent(b.String())
}

func (o *execOutput) handleKey(msg tea.KeyMsg, keys ui.KeyMap) {
	switch {
	case key.Matches(msg, keys.Back) || msg.String() == "q" || msg.String() == "enter":
		o.close()
	case key.Matches(msg, keys.Top):
		o.viewport.GotoTop()
	case key.Matches(msg, keys.Bottom):
		o.viewport.GotoBottom()
	case key.Matches(msg, keys.Down):
		o.viewport.ScrollDown(1)
	case key.Matches(msg, keys.Up):
		o.viewport.ScrollUp(1)
	case msg.Type == tea.KeyPgDown || msg.Type == tea.KeyPgUp:
		o.viewport, _ = o.viewport.Update(msg)
	}
}

func (o execOutput) View(theme ui.Theme) string {
	code := theme.StatusOK.Render(fmt.Sprintf("退出码 %d", o.exitCode))
	if o.exitCode != 0 {
		code = theme.StatusError.Render(fmt.Sprintf("退出码 %d", o.exitCode))
	}
	head := theme.DetailSection.Render("容器 " + o.title + " 命令输出")
	if o.heading != "" {
		head = theme.DetailSection.Render(o.heading)
	}
	meta := theme.Hint.Render("命令: " + o.command)
	if o.truncated {
		meta += " " + theme.StatusError.Render("(输出已截断)")
	}
	toolbar := head + "\n" + meta + "  " + code
	body := o.viewport.View()
	footer := theme.Hint.Render("j/k ↑/↓ PgUp/PgDn g/G 滚动   Esc/q/Enter 关闭")
	return toolbar + "\n" + body + "\n" + footer
}
