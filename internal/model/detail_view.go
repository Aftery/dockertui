package model

import (
	"fmt"
	"sort"
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

type detailTab int

const (
	detailTabOverview detailTab = iota
	detailTabLogs
	detailTabStats
	detailTabEnv
	detailTabMounts
	detailTabCount
)

var detailTabNames = [detailTabCount]string{
	"概览",
	"日志",
	"资源",
	"环境变量",
	"挂载",
}

type detailView struct {
	containerID    string
	containerName  string
	shortID        string
	tab            detailTab
	detail         dockerx.ContainerDetail
	hasDetail      bool
	inspectLoading bool
	inspectErr     error

	overviewVP viewport.Model
	envVP      viewport.Model
	mountsVP   viewport.Model
	logs       logsView
	stats      statsView

	width  int
	height int
}

func newDetailView(width, height int) detailView {
	contentH := maxInt(1, height-3)
	vpW := maxInt(1, width)
	return detailView{
		overviewVP: viewport.New(vpW, contentH),
		envVP:      viewport.New(vpW, contentH),
		mountsVP:   viewport.New(vpW, contentH),
		logs:       newLogsView(width, contentH),
		stats:      newStatsView(width, contentH),
		width:      width,
		height:     height,
	}
}

func (d *detailView) setSize(width, height int) {
	d.width = width
	d.height = height
	contentH := maxInt(1, height-3)
	vpW := maxInt(1, width)

	d.overviewVP.Width = vpW
	d.overviewVP.Height = contentH
	d.envVP.Width = vpW
	d.envVP.Height = contentH
	d.mountsVP.Width = vpW
	d.mountsVP.Height = contentH
	d.logs.setSize(width, contentH)
	d.stats.setSize(width, contentH)
}

func (d *detailView) open(summary dockerx.ContainerSummary, tab detailTab, cli dockerx.Client, theme ui.Theme) tea.Cmd {
	return d.openHost(summary, tab, cli, 0, theme)
}

func (d *detailView) openHost(summary dockerx.ContainerSummary, tab detailTab, cli dockerx.Client, hostGen uint64, theme ui.Theme) tea.Cmd {
	d.stopStreams()

	d.containerID = summary.ID
	d.containerName = summary.Name
	d.shortID = summary.ShortID
	if d.shortID == "" && len(summary.ID) > 12 {
		d.shortID = summary.ID[:12]
	}
	d.tab = tab
	d.detail = dockerx.ContainerDetail{}
	d.hasDetail = false
	d.inspectLoading = true
	d.inspectErr = nil
	d.syncContent(theme)
	d.overviewVP.GotoTop()
	d.envVP.GotoTop()
	d.mountsVP.GotoTop()

	cmds := []tea.Cmd{inspectContainerCmdHost(cli, hostGen, summary.ID)}
	switch tab {
	case detailTabLogs:
		if cmd := d.logs.startHost(cli, summary.ID, hostGen); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case detailTabStats:
		if cmd := d.stats.startHost(cli, summary.ID, hostGen); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (d *detailView) setDetail(detail dockerx.ContainerDetail, theme ui.Theme) {
	d.detail = detail
	d.hasDetail = true
	d.inspectLoading = false
	d.inspectErr = nil
	if detail.Name != "" {
		d.containerName = detail.Name
	}
	if detail.ShortID != "" {
		d.shortID = detail.ShortID
	}
	d.syncContent(theme)
}

func (d *detailView) switchTab(target detailTab, cli dockerx.Client) tea.Cmd {
	return d.switchTabHost(target, cli, 0)
}

func (d *detailView) switchTabHost(target detailTab, cli dockerx.Client, hostGen uint64) tea.Cmd {
	if target < 0 || target >= detailTabCount || target == d.tab {
		return nil
	}

	if d.tab == detailTabLogs {
		d.logs.stop()
	}
	if d.tab == detailTabStats {
		d.stats.stop()
	}

	d.tab = target
	switch target {
	case detailTabLogs:
		return d.logs.startHost(cli, d.containerID, hostGen)
	case detailTabStats:
		return d.stats.startHost(cli, d.containerID, hostGen)
	default:
		return nil
	}
}

func (d *detailView) stopStreams() {
	d.logs.stop()
	d.stats.stop()
}

func (d *detailView) handleKey(msg tea.KeyMsg, keys ui.KeyMap, cli dockerx.Client) tea.Cmd {
	return d.handleKeyHost(msg, keys, cli, 0)
}

func (d *detailView) handleKeyHost(msg tea.KeyMsg, keys ui.KeyMap, cli dockerx.Client, hostGen uint64) tea.Cmd {
	switch {
	case key.Matches(msg, keys.NextTab):
		next := (d.tab + 1) % detailTabCount
		return d.switchTabHost(next, cli, hostGen)
	case key.Matches(msg, keys.PrevTab):
		prev := (d.tab - 1 + detailTabCount) % detailTabCount
		return d.switchTabHost(prev, cli, hostGen)
	case key.Matches(msg, keys.Logs):
		return d.switchTabHost(detailTabLogs, cli, hostGen)
	case key.Matches(msg, keys.Stats):
		return d.switchTabHost(detailTabStats, cli, hostGen)
	}

	switch msg.String() {
	case "1":
		return d.switchTabHost(detailTabOverview, cli, hostGen)
	case "2":
		return d.switchTabHost(detailTabLogs, cli, hostGen)
	case "3":
		return d.switchTabHost(detailTabStats, cli, hostGen)
	case "4":
		return d.switchTabHost(detailTabEnv, cli, hostGen)
	case "5":
		return d.switchTabHost(detailTabMounts, cli, hostGen)
	}

	switch d.tab {
	case detailTabLogs:
		d.logs.handleKey(msg, keys)
	case detailTabOverview:
		scrollViewport(&d.overviewVP, msg, keys)
	case detailTabEnv:
		scrollViewport(&d.envVP, msg, keys)
	case detailTabMounts:
		scrollViewport(&d.mountsVP, msg, keys)
	}
	return nil
}

func scrollViewport(vp *viewport.Model, msg tea.KeyMsg, keys ui.KeyMap) {
	switch {
	case key.Matches(msg, keys.Top):
		vp.GotoTop()
	case key.Matches(msg, keys.Bottom):
		vp.GotoBottom()
	case key.Matches(msg, keys.Down):
		vp.ScrollDown(1)
	case key.Matches(msg, keys.Up):
		vp.ScrollUp(1)
	case msg.Type == tea.KeyPgDown || msg.Type == tea.KeyPgUp:
		*vp, _ = vp.Update(msg)
	}
}

func (d *detailView) syncContent(theme ui.Theme) {
	if !d.hasDetail {
		msg := theme.Hint.Render("正在加载容器详情...")
		if d.inspectErr != nil {
			msg = theme.StatusError.Render(fmt.Sprintf("加载容器详情失败: %v", d.inspectErr))
		}
		d.overviewVP.SetContent(msg)
		d.envVP.SetContent(msg)
		d.mountsVP.SetContent(msg)
		return
	}

	d.overviewVP.SetContent(renderOverviewContent(d.detail, theme))
	d.envVP.SetContent(renderEnvContent(d.detail.Env, theme))
	d.mountsVP.SetContent(renderMountsContent(d.detail.Mounts, theme))
}

func renderOverviewContent(det dockerx.ContainerDetail, theme ui.Theme) string {
	var b strings.Builder
	writeKV(&b, theme, "ID", det.ID)
	writeKV(&b, theme, "Name", det.Name)
	writeKV(&b, theme, "Image", det.Image)
	writeKV(&b, theme, "State", theme.StateBadge(det.State))
	writeKV(&b, theme, "Status", fallbackDash(det.Status))
	writeKV(&b, theme, "Created", fallbackDash(det.Created))
	writeKV(&b, theme, "StartedAt", fallbackDash(det.StartedAt))
	writeKV(&b, theme, "RestartCount", fmt.Sprintf("%d", det.RestartCount))
	writeKV(&b, theme, "Platform", fallbackDash(det.Platform))
	writeKV(&b, theme, "Entrypoint", fallbackDash(det.Entrypoint))
	writeKV(&b, theme, "Command", fallbackDash(det.Command))
	writeKV(&b, theme, "WorkingDir", fallbackDash(det.WorkingDir))
	writeKV(&b, theme, "IPAddress", fallbackDash(det.IPAddress))
	writeKV(&b, theme, "Networks", fallbackDash(strings.Join(det.Networks, ", ")))
	writeKV(&b, theme, "Ports", ui.FormatPorts(det.Ports))

	b.WriteString("\n" + theme.DetailSection.Render("Labels") + "\n")
	if len(det.Labels) == 0 {
		b.WriteString(theme.Hint.Render("  -") + "\n")
	} else {
		keys := make([]string, 0, len(det.Labels))
		for k := range det.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("  " + theme.DetailLabel.Render(k+"=") + theme.DetailValue.Render(det.Labels[k]) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderEnvContent(env []string, theme ui.Theme) string {
	if len(env) == 0 {
		return theme.Hint.Render("无环境变量")
	}
	var b strings.Builder
	b.WriteString(theme.DetailSection.Render(fmt.Sprintf("环境变量 (%d)", len(env))) + "\n\n")
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			b.WriteString(theme.DetailLabel.Render(k+"=") + theme.DetailValue.Render(v) + "\n")
		} else {
			b.WriteString(theme.DetailValue.Render(entry) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderMountsContent(mounts []dockerx.MountInfo, theme ui.Theme) string {
	if len(mounts) == 0 {
		return theme.Hint.Render("无挂载卷")
	}
	var b strings.Builder
	b.WriteString(theme.DetailSection.Render(fmt.Sprintf("挂载列表 (%d)", len(mounts))) + "\n\n")
	for _, m := range mounts {
		rw := "RO"
		if m.RW {
			rw = "RW"
		}
		mType := fallbackDash(m.Type)
		modePart := ""
		if m.Mode != "" {
			modePart = " (" + m.Mode + ")"
		}
		b.WriteString(fmt.Sprintf("%s  %s -> %s  [%s]%s\n",
			theme.DetailLabel.Render("["+mType+"]"),
			theme.DetailValue.Render(fallbackDash(m.Source)),
			theme.DetailValue.Render(fallbackDash(m.Destination)),
			rw,
			modePart,
		))
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeKV(b *strings.Builder, theme ui.Theme, label, value string) {
	lbl := theme.DetailLabel.Render(ui.PadDisplay(label+":", 14))
	b.WriteString(lbl + " " + theme.DetailValue.Render(value) + "\n")
}

func fallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func (d detailView) View(theme ui.Theme) string {
	name := d.containerName
	if name == "" {
		name = d.shortID
	}
	stateBadge := ""
	if d.hasDetail {
		stateBadge = "  " + theme.StateBadge(d.detail.State)
	}
	titleLine := theme.DetailSection.Render(fmt.Sprintf("容器详情: %s (%s)", name, d.shortID)) + stateBadge

	tabs := make([]string, detailTabCount)
	for i := detailTab(0); i < detailTabCount; i++ {
		label := fmt.Sprintf("%d:%s", int(i)+1, detailTabNames[i])
		if i == d.tab {
			tabs[i] = theme.DetailTabActive.Render(label)
		} else {
			tabs[i] = theme.DetailTabInactive.Render(label)
		}
	}
	tabBar := strings.Join(tabs, " ")

	var content string
	switch d.tab {
	case detailTabOverview:
		content = d.overviewVP.View()
	case detailTabLogs:
		content = d.logs.View(theme)
	case detailTabStats:
		content = d.stats.View(theme)
	case detailTabEnv:
		content = d.envVP.View()
	case detailTabMounts:
		content = d.mountsVP.View()
	}

	return titleLine + "\n" + tabBar + "\n\n" + content
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
