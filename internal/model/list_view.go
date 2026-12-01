package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/ui"
)

// now is the reference time used for relative timestamps. Extracted so tests
// can reason about a single clock read per render.
func (m App) now() time.Time { return time.Now() }

// renderResourceList renders the active resource table plus the optional
// filter/pull/create/build status line above it.
func (m App) renderResourceList() string {
	cols := ui.ResourceColumns(int(m.resource), m.width)
	body := m.renderWindowedTable(m.currentRows(), cols)

	parts := make([]string, 0, 3)
	if line := m.renderListStatusLine(); line != "" {
		parts = append(parts, line)
	}
	if ind := m.pageIndicator(); ind != "" {
		parts = append(parts, m.theme.Hint.Render(ind))
	}
	parts = append(parts, body)
	return strings.Join(parts, "\n")
}

// renderListStatusLine renders the filter editor/indicator, the image-pull
// prompt/progress line, the create form, or the build form/status — whichever
// is active.
func (m App) renderListStatusLine() string {
	if m.filterActive || m.filter != "" {
		return m.renderFilterLine()
	}
	if m.createForm.open {
		return m.renderCreateFormLine()
	}
	if m.runForm.open {
		return m.renderRunFormLine()
	}
	if m.resource == resImages {
		if m.buildForm.open {
			return m.renderBuildFormLine()
		}
		if m.pull.promptOpen {
			return m.pull.text.View()
		}
		if m.pull.active {
			return m.renderPullLine()
		}
		if m.build.active {
			return m.renderBuildStatusLine()
		}
	}
	return ""
}

func (m App) renderFilterLine() string {
	if m.filterActive {
		return m.filterInput.View()
	}
	matched := m.itemCount()
	total := m.totalCount()
	return m.theme.Hint.Render(fmt.Sprintf(
		"filter: %q (%d/%d) — 按 / 修改，Esc 清除",
		m.filter, matched, total,
	))
}

func (m App) renderPullLine() string {
	text := fmt.Sprintf("%s %s", actionDisplayName("pull"), m.pull.ref)
	if m.pull.id != "" {
		text += " " + m.pull.id
	}
	if m.pull.status != "" {
		text += "  " + m.pull.status
	}
	if m.pull.total > 0 {
		pct := float64(m.pull.current) / float64(m.pull.total) * 100
		text += "  " + ui.FormatPercent(pct)
		text += "  " + m.theme.RenderProgressBar(pct, 16)
	}
	return m.theme.ToastInfo.Render(text)
}

// renderHeader renders the resource tab bar with the active tab highlighted.
func (m App) renderHeader() string {
	tabs := make([]string, 0, resCount)
	for i := resourceKind(0); i < resCount; i++ {
		label := resourceTabs[i]
		if i == m.resource {
			tabs = append(tabs, m.theme.ActiveTab.Render(label))
			continue
		}
		tabs = append(tabs, m.theme.InactiveTab.Render(label))
	}
	title := m.theme.Header.Render("dockertui")
	return title + "  " + strings.Join(tabs, " ")
}

func (m App) renderToast() string {
	if !m.toast.visible || m.toast.message == "" {
		return ""
	}
	style := m.theme.ToastInfo
	switch m.toast.level {
	case toastSuccess:
		style = m.theme.ToastSuccess
	case toastError:
		style = m.theme.ToastError
	}
	msg := m.toast.message
	if m.width > 0 {
		// Truncate rather than let the style wrap onto a second line, which would
		// shift the whole layout up.
		inner := m.width - 2
		msg = ui.PadDisplay(ui.TruncateDisplay(msg, inner), inner)
	}
	return style.Render(msg)
}

// resourceCounts summarises the active tab for the status bar.
func (m App) resourceCounts() string {
	switch m.resource {
	case resImages:
		return fmt.Sprintf("Images: %d", len(m.images))
	case resNetworks:
		return fmt.Sprintf("Networks: %d", len(m.networks))
	case resVolumes:
		return fmt.Sprintf("Volumes: %d", len(m.volumes))
	default:
		running := 0
		for _, c := range m.containers {
			if c.State == "running" {
				running++
			}
		}
		return fmt.Sprintf("Containers: %d (%d running)", len(m.containers), running)
	}
}

func (m App) listHints() (short, full string) {
	switch m.resource {
	case resImages:
		return "r:运行 P:拉取 b:构建 T:tag d:删除 C:Compose /:过滤 h:主机 ?:帮助",
			"j/k:移动 Enter:详情 r:运行 P:拉取 b:构建 T:tag d:删除 p:清理 C:Compose D:磁盘 /:过滤 h:切换主机 E:事件 Tab:切换资源 R:刷新 ?:帮助 q:退出"
	case resNetworks:
		return "n:创建 d:删除 p:清理 C:Compose /:过滤 h:主机 ?:帮助",
			"j/k:移动 Enter:详情 n:创建 d:删除 p:清理 C:Compose D:磁盘 /:过滤 h:切换主机 E:事件 Tab:切换资源 R:刷新 ?:帮助 q:退出"
	case resVolumes:
		return "n:创建 d:删除 p:清理 C:Compose /:过滤 h:主机 ?:帮助",
			"j/k:移动 Enter:详情 n:创建 d:删除 p:清理 C:Compose D:磁盘 /:过滤 h:切换主机 E:事件 Tab:切换资源 R:刷新 ?:帮助 q:退出"
	default:
		return "s:启动 S:停止 d:删除 e:终端 C:Compose Enter:详情 ?:帮助",
			"j/k:移动 Enter:详情 s:启动 S:停止 r:重启 d:删除 l:日志 t:资源 e:终端 p:system prune C:Compose /:过滤 h:切换主机 E:事件 R:刷新 Tab:切换资源 ?:帮助 q:退出"
	}
}

// minimalHints is the last-resort hint set, kept when even shortHints does not
// fit. Without it a wide-but-not-wide-enough terminal would drop every hint and
// leave the user with no discoverable keys at all.
func (m App) minimalHints() string {
	switch m.resource {
	case resImages:
		return "r:运行 P:拉取 b:构建 h:主机 ?:帮助"
	case resNetworks, resVolumes:
		return "n:创建 h:主机 ?:帮助"
	default:
		return "p:system prune h:主机 ?:帮助"
	}
}

func (m App) renderStatusBar() string {
	connBadge := m.theme.StatusOK.Render("● Connected")
	switch m.view {
	case viewError:
		connBadge = m.theme.StatusError.Render("● Disconnected")
	case viewLoading:
		connBadge = m.theme.Hint.Render("● Connecting...")
	}

	updated := "--:--:--"
	if !m.lastUpdated.IsZero() {
		updated = m.lastUpdated.Format("15:04:05")
	}

	endpoint := m.host.URL
	if m.client != nil && m.client.Endpoint() != "" {
		endpoint = m.client.Endpoint()
	}

	counts := m.resourceCounts()
	shortHints, fullHints := m.listHints()
	if m.view == viewDetail {
		shortHints = "Tab:切换 s:启动 S:停止 e:终端 d:删除 ?:帮助 Esc:返回"
		fullHints = "Tab/1-5:切换 s:启动 S:停止 r:重启 e:终端 d:删除 ?:帮助 Esc/q:返回"
	}

	withEndpoint := fmt.Sprintf(
		"Host: %s (%s) | %s | %s | Updated: %s",
		m.host.Name,
		endpoint,
		connBadge,
		counts,
		updated,
	)
	countsOnly := fmt.Sprintf(
		"Host: %s | %s | %s | %s",
		m.host.Name,
		connBadge,
		counts,
		updated,
	)

	if m.width <= 0 {
		return m.theme.StatusBar.Render(withEndpoint + " | " + fullHints)
	}

	// The status bar style adds one space of padding on each side.
	avail := m.width - 2
	if avail < 1 {
		avail = 1
	}

	// Progressive degradation. The hint section is what makes the app
	// discoverable, so it degrades last: the facts on the left are shortened
	// (dropping the endpoint, then truncating) before any hint is removed.
	minimal := m.minimalHints()
	full := []string{
		withEndpoint + " | " + fullHints,
		withEndpoint + " | " + shortHints,
		countsOnly + " | " + shortHints,
		countsOnly + " | " + minimal,
	}
	for _, c := range full {
		if ui.PlainWidth(c) <= avail {
			return m.theme.StatusBar.Render(ui.PadDisplay(c, avail))
		}
	}

	// Still too narrow: pin the minimal hints to the right edge and give the
	// remaining cells to the facts, truncating them if needed.
	hintWidth := ui.PlainWidth(minimal)
	gap := len(" | ")
	factWidth := avail - hintWidth - gap
	if factWidth <= 0 {
		// Terminal can only fit the hints; show them truncated rather than blank.
		return m.theme.StatusBar.Render(ui.PadDisplay(ui.TruncateDisplay(minimal, avail), avail))
	}

	facts := countsOnly
	if ui.PlainWidth(facts) > factWidth {
		facts = ui.TruncateDisplay(facts, factWidth)
	}
	text := ui.PadDisplay(facts, factWidth) + " | " + minimal
	return m.theme.StatusBar.Render(ui.PadDisplay(text, avail))
}

func (m App) renderErrorView() string {
	endpoint := m.host.URL
	if m.client != nil && m.client.Endpoint() != "" {
		endpoint = m.client.Endpoint()
	}

	var b strings.Builder
	b.WriteString(m.theme.ErrorTitle.Render("无法连接到 Docker Daemon"))
	b.WriteString("\n\n")
	fmt.Fprintf(&b, "Host:   %s\n", m.host.Name)
	fmt.Fprintf(&b, "Target: %s\n", endpoint)
	if m.probeErr != nil {
		fmt.Fprintf(&b, "Error:  %v\n", m.probeErr)
	}
	if m.startErr != nil {
		fmt.Fprintf(&b, "Start:  %v\n", m.startErr)
	}

	b.WriteString("\n")
	if hint := diagnoseConnectionError(m.probeErr); hint != "" {
		b.WriteString(m.theme.Hint.Render("建议: " + hint))
		b.WriteString("\n\n")
	}

	actions := []string{"[r] 重试探测"}
	if canOfferSystemdStart(endpoint, m.hasSystemd()) {
		actions = append(actions, "[s] 尝试启动 dockerd（需 sudo）")
	}
	actions = append(actions, "[q] 退出")
	b.WriteString(strings.Join(actions, "   "))

	box := m.theme.ErrorBox.Render(b.String())
	return box
}

func diagnoseConnectionError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "permission denied"):
		return "当前用户无权访问 Docker socket，请确认已加入 docker 组（sudo usermod -aG docker $USER）或检查权限。"
	case strings.Contains(msg, "no such file"), strings.Contains(msg, "connection refused"):
		return "Docker daemon 未运行或 socket 路径不存在，请先启动 Docker 服务。"
	case strings.Contains(msg, "tls"), strings.Contains(msg, "x509"), strings.Contains(msg, "certificate"):
		return "TLS 连接或证书校验失败，请检查 config.yaml 中的 tls_ca / tls_cert / tls_key 配置。"
	default:
		return "请检查 Docker 服务状态及主机连接配置。"
	}
}
