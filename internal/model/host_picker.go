package model

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type hostPickerView struct {
	open       bool
	cursor     int
	offset     int
	returnView viewKind
}

// hostSwitchResultMsg is tagged with the generation reserved when the user
// confirmed the switch. A result for a superseded switch must not affect UI.
type hostSwitchResultMsg struct {
	hostGen uint64
	host    config.HostConfig
	client  dockerx.Client
	err     error
}

// hostSnapshot is the minimum host-bound state needed to recover a failed
// switch without discarding the user's previous list or detail view.
type hostSnapshot struct {
	view         viewKind
	resource     resourceKind
	containers   []dockerx.ContainerSummary
	images       []dockerx.ImageSummary
	networks     []dockerx.NetworkSummary
	volumes      []dockerx.VolumeSummary
	cursors      [resCount]int
	offsets      [resCount]int
	loaded       [resCount]bool
	filter       string
	filterActive bool
	filterInput  textInputState
	detail       detailView
	lastUpdated  time.Time
}

type hostRestorePoint struct {
	host   config.HostConfig
	client dockerx.Client
	state  hostSnapshot
}

func (m App) openHostPicker() (tea.Model, tea.Cmd) {
	hosts := []config.HostConfig{m.host}
	if m.hostManager != nil {
		if configured := m.hostManager.Hosts(); len(configured) > 0 {
			hosts = configured
		}
	}
	if m.view == viewDetail {
		m.detail.stopStreams()
		m.view = viewContainers
	}
	m.hostPicker = hostPickerView{open: true, returnView: m.view}
	if current := m.host.Name; current != "" {
		for i := range hosts {
			if hosts[i].Name == current {
				m.hostPicker.cursor = i
				break
			}
		}
	}
	return m, nil
}

func (m App) handleHostPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	hosts := m.hostPickerHosts()
	switch msg.String() {
	case "esc", "q":
		m.hostPicker.open = false
		return m, nil
	case "up", "k":
		m.hostPicker.move(-1, len(hosts))
	case "down", "j":
		m.hostPicker.move(1, len(hosts))
	case "home", "g":
		m.hostPicker.cursor = 0
	case "end", "G":
		if len(hosts) > 0 {
			m.hostPicker.cursor = len(hosts) - 1
		}
	case "enter":
		m.hostPicker.open = false
		if len(hosts) == 0 {
			return m.toastModel(toastInfo, "没有可切换的 Docker host")
		}
		return m.beginHostSwitch(hosts[m.hostPicker.cursor].Name)
	default:
		// All other keys are captured so no list/detail shortcut fires.
	}
	return m, nil
}

func (p *hostPickerView) move(delta, count int) {
	if count == 0 {
		p.cursor = 0
		return
	}
	p.cursor = maxInt(0, minInt(count-1, p.cursor+delta))
}

func (m App) hostPickerHosts() []config.HostConfig {
	if m.hostManager != nil {
		return m.hostManager.Hosts()
	}
	return []config.HostConfig{m.host}
}

func (m App) beginHostSwitch(name string) (tea.Model, tea.Cmd) {
	manager := m.hostManager
	if manager == nil {
		return m.toastModel(toastError, "当前为单 host 模式，没有 HostManager 可切换")
	}
	m.hostRestore = hostRestorePoint{host: m.host, client: m.client, state: m.snapshotHostState()}

	m.hostGen++
	m.hostSwitching = true
	m.stopEventStream()
	m.detail.stopStreams()
	m.pull.stop()
	m.hostPicker.open = false
	m.confirm.close()
	m.help.close()
	m.resDetail.close()
	m.pull.promptOpen = false
	m.filter = ""
	m.filterActive = false
	m.filterInput.setValue("")
	m.containers, m.images, m.networks, m.volumes = nil, nil, nil, nil
	m.cursors, m.offsets, m.loaded = [resCount]int{}, [resCount]int{}, [resCount]bool{}
	m.resource = resContainers
	m.refreshing = true
	m.lastUpdated = time.Time{}
	m.probeErr, m.startErr = nil, nil
	m.view = viewLoading

	hostGen := m.hostGen
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		host, client, err := manager.Switch(ctx, name)
		return hostSwitchResultMsg{hostGen: hostGen, host: host, client: client, err: err}
	}
}

func (m App) snapshotHostState() hostSnapshot {
	return hostSnapshot{
		view: m.view, resource: m.resource,
		containers: m.containers, images: m.images, networks: m.networks, volumes: m.volumes,
		cursors: m.cursors, offsets: m.offsets, loaded: m.loaded,
		filter: m.filter, filterActive: m.filterActive, filterInput: m.filterInput,
		detail: m.detail, lastUpdated: m.lastUpdated,
	}
}

func (m App) handleHostSwitchResult(msg hostSwitchResultMsg) (tea.Model, tea.Cmd) {
	// Zero is useful for direct legacy tests; production commands always tag.
	if msg.hostGen != 0 && msg.hostGen != m.hostGen {
		return m, nil
	}
	m.hostSwitching = false
	if msg.err != nil {
		// host/client are deliberately still the old pair. Restore user state
		// and surface a clear error rather than tearing down the current host.
		restore := m.hostRestore
		m.host, m.client = restore.host, restore.client
		m.view, m.resource = restore.state.view, restore.state.resource
		m.containers, m.images, m.networks, m.volumes = restore.state.containers, restore.state.images, restore.state.networks, restore.state.volumes
		m.cursors, m.offsets, m.loaded = restore.state.cursors, restore.state.offsets, restore.state.loaded
		m.filter, m.filterActive, m.filterInput = restore.state.filter, restore.state.filterActive, restore.state.filterInput
		m.detail = restore.state.detail
		m.lastUpdated = restore.state.lastUpdated
		m.refreshing = false
		m.probeErr = fmt.Errorf("切换 host 失败: %w", msg.err)
		if m.view == viewLoading {
			m.view = viewError
		}
		return m, m.setToast(toastError, m.probeErr.Error())
	}
	m.host, m.client = msg.host, msg.client
	m.hostRestore = hostRestorePoint{}
	m.view = viewContainers
	m.resource = resContainers
	m.refreshing = true
	return m, tea.Batch(m.startEventStream(), m.fetchContainersCmd(), m.tickCmd())
}

func (m App) hostPickerView(width, height int, theme ui.Theme) string {
	hosts := m.hostPickerHosts()
	var b strings.Builder
	b.WriteString(theme.HostPickerTitle.Render("切换 Docker host"))
	b.WriteString("\n\n")
	if len(hosts) == 0 {
		b.WriteString(theme.HostPickerItem.Render("  没有配置 host"))
	}
	rows := maxInt(1, height-7)
	if m.hostPicker.cursor < m.hostPicker.offset {
		m.hostPicker.offset = m.hostPicker.cursor
	}
	if m.hostPicker.cursor >= m.hostPicker.offset+rows {
		m.hostPicker.offset = m.hostPicker.cursor - rows + 1
	}
	end := minInt(len(hosts), m.hostPicker.offset+rows)
	for i := m.hostPicker.offset; i < end; i++ {
		host := hosts[i]
		current := host.Name == m.host.Name
		line := "  " + host.Name
		if current {
			line += "  ● 当前"
		}
		if endpoint := sanitizeEndpoint(host.URL); endpoint != "" {
			line += "  " + ui.TruncateDisplay(endpoint, maxInt(12, width-16))
		}
		switch {
		case i == m.hostPicker.cursor:
			line = theme.HostPickerSelected.Render(line)
		case current:
			line = theme.HostPickerCurrent.Render(line)
		default:
			line = theme.HostPickerItem.Render(line)
		}
		b.WriteString(line)
		if i < end-1 {
			b.WriteString("\n")
		}
	}
	b.WriteString("\n\n")
	b.WriteString(theme.Hint.Render("j/k 或 ↑/↓ 选择   Enter 切换   Esc 取消"))
	box := theme.HostPickerBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

func sanitizeEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil {
		u.User = nil
		return u.Redacted()
	}
	// Never render credentials even if an unusual endpoint is not a URL.
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		raw = raw[at+1:]
	}
	return raw
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
