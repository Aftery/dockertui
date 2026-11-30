package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

type statsEventMsg struct {
	hostGen uint64
	gen     uint64
	event   stream.StatsEvent
}

type statsView struct {
	hostGen     uint64
	containerID string
	sample      dockerx.StatsSample
	hasSample   bool
	streamCh    <-chan stream.StatsEvent
	cancel      context.CancelFunc
	gen         uint64
	streaming   bool
	eof         bool
	err         error
	width       int
	height      int
}

func newStatsView(width, height int) statsView {
	return statsView{
		width:  width,
		height: height,
	}
}

func (s *statsView) setSize(width, height int) {
	s.width = width
	s.height = height
}

func (s *statsView) start(cli dockerx.Client, containerID string) tea.Cmd {
	return s.startHost(cli, containerID, 0)
}

func (s *statsView) startHost(cli dockerx.Client, containerID string, hostGen uint64) tea.Cmd {
	s.stop()
	s.hostGen = hostGen
	s.containerID = containerID
	s.hasSample = false
	s.sample = dockerx.StatsSample{}
	s.eof = false
	s.err = nil

	if cli == nil {
		s.err = fmt.Errorf("docker client is nil")
		s.streaming = false
		return nil
	}

	s.gen++
	ch, cancel := stream.StartStatsStream(context.Background(), cli, containerID)
	s.streamCh = ch
	s.cancel = cancel
	s.streaming = true
	return waitNextStatsCmdHost(hostGen, s.gen, ch)
}

func (s *statsView) stop() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.streamCh = nil
	s.streaming = false
	s.gen++
}

func (s *statsView) handleEvent(msg statsEventMsg) (tea.Cmd, error) {
	if msg.gen != s.gen {
		return nil, nil
	}
	if msg.event.Err != nil {
		s.err = msg.event.Err
		s.streaming = false
		return nil, msg.event.Err
	}
	if msg.event.EOF {
		s.eof = true
		s.streaming = false
		return nil, nil
	}
	s.sample = msg.event.Sample
	s.hasSample = true
	return waitNextStatsCmdHost(s.hostGen, s.gen, s.streamCh), nil
}

func (s statsView) View(theme ui.Theme) string {
	status := theme.Hint.Render("idle")
	switch {
	case s.err != nil:
		status = theme.StatusError.Render("error")
	case s.streaming:
		status = theme.StatusOK.Render("streaming")
	case s.eof:
		status = theme.Hint.Render("EOF")
	}

	var b strings.Builder
	b.WriteString(theme.DetailSection.Render("实时资源监控") + "  " + status + "\n\n")

	if s.err != nil {
		b.WriteString(theme.StatusError.Render(fmt.Sprintf("资源流错误: %v", s.err)))
		return b.String()
	}

	if !s.hasSample {
		if s.eof {
			b.WriteString(theme.Hint.Render("容器未运行或资源监控流已结束"))
		} else {
			b.WriteString(theme.Hint.Render("正在采集实时资源指标..."))
		}
		return b.String()
	}

	barWidth := 28
	if s.width > 0 {
		barWidth = s.width - 48
		if barWidth < 12 {
			barWidth = 12
		}
		if barWidth > 40 {
			barWidth = 40
		}
	}

	memLimit := "无限制"
	if s.sample.MemLimitBytes > 0 {
		memLimit = ui.FormatBytes(s.sample.MemLimitBytes)
	}

	ts := "-"
	if !s.sample.Timestamp.IsZero() {
		ts = s.sample.Timestamp.Format("15:04:05")
	}

	writeStatRow(&b, theme, "CPU 使用率", fmt.Sprintf("%s  %s",
		theme.RenderProgressBar(s.sample.CPUPercent, barWidth),
		ui.FormatPercent(s.sample.CPUPercent),
	))
	writeStatRow(&b, theme, "内存使用", fmt.Sprintf("%s  %s / %s (%s)",
		theme.RenderProgressBar(s.sample.MemPercent, barWidth),
		ui.FormatBytes(s.sample.MemUsageBytes),
		memLimit,
		ui.FormatPercent(s.sample.MemPercent),
	))
	writeStatRow(&b, theme, "网络 I/O", fmt.Sprintf("Rx: %s   Tx: %s",
		ui.FormatBytes(s.sample.NetRxBytes),
		ui.FormatBytes(s.sample.NetTxBytes),
	))
	writeStatRow(&b, theme, "磁盘 I/O", fmt.Sprintf("Read: %s   Write: %s",
		ui.FormatBytes(s.sample.BlockRead),
		ui.FormatBytes(s.sample.BlockWrite),
	))
	writeStatRow(&b, theme, "PIDs", fmt.Sprintf("%d", s.sample.PIDs))
	writeStatRow(&b, theme, "采样时间", ts)

	return b.String()
}

func writeStatRow(b *strings.Builder, theme ui.Theme, label, val string) {
	lbl := theme.DetailLabel.Render(ui.PadDisplay(label, 12))
	b.WriteString(lbl + "  " + theme.DetailValue.Render(val) + "\n")
}

func waitNextStatsCmd(gen uint64, ch <-chan stream.StatsEvent) tea.Cmd {
	return waitNextStatsCmdHost(gen, 0, ch)
}

func waitNextStatsCmdHost(hostGen, gen uint64, ch <-chan stream.StatsEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return statsEventMsg{hostGen: hostGen, gen: gen, event: stream.StatsEvent{EOF: true}}
		}
		return statsEventMsg{hostGen: hostGen, gen: gen, event: ev}
	}
}
