package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

type logEventMsg struct {
	hostGen uint64
	gen     uint64
	event   stream.LogEvent
}

type logsView struct {
	hostGen     uint64
	containerID string
	viewport    viewport.Model
	buffer      *stream.LogBuffer
	follow      bool
	streamCh    <-chan stream.LogEvent
	cancel      context.CancelFunc
	gen         uint64
	streaming   bool
	eof         bool
	err         error
	width       int
	height      int
}

func newLogsView(width, height int) logsView {
	vpW := maxInt(1, width)
	vpH := maxInt(1, height-2)
	return logsView{
		viewport: viewport.New(vpW, vpH),
		buffer:   stream.NewLogBuffer(stream.DefaultLogBufferLines),
		follow:   true,
		width:    width,
		height:   height,
	}
}

func (l *logsView) setSize(width, height int) {
	l.width = width
	l.height = height
	l.viewport.Width = maxInt(1, width)
	l.viewport.Height = maxInt(1, height-2)
	if l.follow {
		l.viewport.GotoBottom()
	}
}

func (l *logsView) start(cli dockerx.Client, containerID string) tea.Cmd {
	return l.startHost(cli, containerID, 0)
}

func (l *logsView) startHost(cli dockerx.Client, containerID string, hostGen uint64) tea.Cmd {
	l.stop()
	l.hostGen = hostGen
	l.containerID = containerID
	l.buffer = stream.NewLogBuffer(stream.DefaultLogBufferLines)
	l.follow = true
	l.eof = false
	l.err = nil
	l.viewport.SetContent("")
	l.viewport.GotoTop()

	if cli == nil {
		l.err = fmt.Errorf("docker client is nil")
		l.streaming = false
		return nil
	}

	l.gen++
	ch, cancel := stream.StartLogStream(
		context.Background(),
		cli,
		containerID,
		dockerx.LogOptions{
			Follow:     true,
			Tail:       "200",
			Timestamps: true,
		},
	)
	l.streamCh = ch
	l.cancel = cancel
	l.streaming = true
	return waitNextLogCmdHost(hostGen, l.gen, ch)
}

func (l *logsView) stop() {
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
	l.streamCh = nil
	l.streaming = false
	l.gen++
}

func (l *logsView) handleEvent(msg logEventMsg, theme ui.Theme) (tea.Cmd, error) {
	if msg.gen != l.gen {
		return nil, nil
	}
	if len(msg.event.Lines) > 0 {
		if l.buffer == nil {
			l.buffer = stream.NewLogBuffer(stream.DefaultLogBufferLines)
		}
		l.buffer.Append(msg.event.Lines...)
		l.syncContent(theme)
	}
	if msg.event.Err != nil {
		l.err = msg.event.Err
		l.streaming = false
		return nil, msg.event.Err
	}
	if msg.event.EOF {
		l.eof = true
		l.streaming = false
		return nil, nil
	}
	return waitNextLogCmdHost(l.hostGen, l.gen, l.streamCh), nil
}

func (l *logsView) handleKey(msg tea.KeyMsg, keys ui.KeyMap) {
	switch {
	case key.Matches(msg, keys.Follow):
		l.follow = !l.follow
		if l.follow {
			l.viewport.GotoBottom()
		}
	case key.Matches(msg, keys.Top):
		l.follow = false
		l.viewport.GotoTop()
	case key.Matches(msg, keys.Bottom):
		l.follow = true
		l.viewport.GotoBottom()
	case key.Matches(msg, keys.Down):
		l.follow = false
		l.viewport.ScrollDown(1)
	case key.Matches(msg, keys.Up):
		l.follow = false
		l.viewport.ScrollUp(1)
	case msg.Type == tea.KeyPgDown || msg.Type == tea.KeyPgUp:
		l.follow = false
		l.viewport, _ = l.viewport.Update(msg)
	}
}

func (l *logsView) syncContent(theme ui.Theme) {
	if l.buffer == nil {
		return
	}
	lines := l.buffer.Lines()
	rendered := make([]string, 0, len(lines))
	for _, ln := range lines {
		var prefix string
		if !ln.Timestamp.IsZero() {
			prefix += theme.LogTimestamp.Render(ln.Timestamp.Format("15:04:05")) + " "
		}
		switch ln.Stream {
		case dockerx.StreamStderr:
			prefix += theme.LogStderr.Render("[ERR]") + " "
			rendered = append(rendered, prefix+theme.LogStderr.Render(ln.Text))
		case dockerx.StreamTTY:
			prefix += theme.LogTTY.Render("[TTY]") + " "
			rendered = append(rendered, prefix+ln.Text)
		default:
			prefix += theme.LogStdout.Render("[OUT]") + " "
			rendered = append(rendered, prefix+ln.Text)
		}
	}

	prevY := l.viewport.YOffset
	l.viewport.SetContent(strings.Join(rendered, "\n"))
	if l.follow {
		l.viewport.GotoBottom()
	} else {
		l.viewport.SetYOffset(prevY)
	}
}

func (l logsView) View(theme ui.Theme) string {
	followBadge := theme.Hint.Render("OFF")
	if l.follow {
		followBadge = theme.StatusOK.Render("ON")
	}
	statusText := theme.Hint.Render("idle")
	switch {
	case l.err != nil:
		statusText = theme.StatusError.Render("error")
	case l.streaming:
		statusText = theme.StatusOK.Render("streaming")
	case l.eof:
		statusText = theme.Hint.Render("EOF")
	}

	lineCount := 0
	if l.buffer != nil {
		lineCount = l.buffer.Len()
	}

	toolbar := fmt.Sprintf(
		"Follow: %s  |  Status: %s  |  Lines: %d  |  %s",
		followBadge,
		statusText,
		lineCount,
		theme.Hint.Render("f:跟随 g/G:首尾 j/k/PgUp/PgDn:滚动"),
	)

	if lineCount == 0 {
		var empty string
		switch {
		case l.err != nil:
			empty = theme.StatusError.Render(fmt.Sprintf("日志流错误: %v", l.err))
		case l.eof:
			empty = theme.Hint.Render("暂无日志输出（日志流已结束）")
		default:
			empty = theme.Hint.Render("正在读取容器日志...")
		}
		return toolbar + "\n\n" + empty
	}

	body := l.viewport.View()
	if l.err != nil {
		body += "\n" + theme.StatusError.Render(fmt.Sprintf("日志流中断: %v", l.err))
	}
	return toolbar + "\n" + body
}

func waitNextLogCmd(gen uint64, ch <-chan stream.LogEvent) tea.Cmd {
	return waitNextLogCmdHost(gen, 0, ch)
}

func waitNextLogCmdHost(hostGen, gen uint64, ch <-chan stream.LogEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return logEventMsg{hostGen: hostGen, gen: gen, event: stream.LogEvent{EOF: true}}
		}
		return logEventMsg{hostGen: hostGen, gen: gen, event: ev}
	}
}
