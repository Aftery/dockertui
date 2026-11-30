package model

import (
	"fmt"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	tea "github.com/charmbracelet/bubbletea"
)

type eventStreamMsg struct {
	hostGen  uint64
	eventGen uint64
	event    stream.Event
}

func waitNextEventCmd(hostGen, eventGen uint64, ch <-chan stream.Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		event, ok := <-ch
		if !ok {
			event = stream.Event{EOF: true}
		}
		return eventStreamMsg{hostGen: hostGen, eventGen: eventGen, event: event}
	}
}

func (m App) toggleEvents() (tea.Model, tea.Cmd) {
	if m.eventsStarted {
		m.stopEventStream()
		m.eventErr = nil
		return m.toastModel(toastInfo, "事件流已停止（按 E 重新连接）")
	}
	if m.client == nil {
		return m.toastModel(toastError, "事件流无法启动: docker client is nil")
	}
	cmd := m.startEventStream()
	toastCmd := m.setToast(toastInfo, "正在连接 Docker 事件流...")
	return m, tea.Batch(cmd, toastCmd)
}

func (m App) handleEventStreamMsg(msg eventStreamMsg) (tea.Model, tea.Cmd) {
	if m.eventStale(msg) {
		return m, nil
	}
	event := msg.event
	if event.Err != nil || event.EOF {
		m.stopEventStream()
		if event.Err != nil {
			m.eventErr = event.Err
			return m.toastModel(toastError, fmt.Sprintf("事件流已停止: %v（按 E 重连）", event.Err))
		}
		m.eventErr = nil
		return m.toastModel(toastInfo, "事件流已结束（按 E 重连）")
	}

	toastCmd := m.setToast(toastInfo, eventToastMessage(event.Event))
	cmds := []tea.Cmd{toastCmd}
	if kind, ok := eventRefreshKind(event.Event); ok && m.view == viewContainers && kind == m.resource && m.loaded[kind] && !m.refreshing {
		m.refreshing = true
		cmds = append(cmds, fetchResourceCmd(m.client, m.hostGen, kind))
	}
	return m, tea.Batch(cmds...)
}

func eventActor(event dockerx.DockerEvent) string {
	if name := event.ActorAttributes["name"]; name != "" {
		return name
	}
	if len(event.ActorID) > 12 {
		return event.ActorID[:12]
	}
	return event.ActorID
}

func eventToastMessage(event dockerx.DockerEvent) string {
	actor := eventActor(event)
	typ, action := event.Type, event.Action
	resource := map[string]string{
		"container": "容器", "image": "镜像", "network": "网络", "volume": "数据卷",
	}[typ]
	actionText := map[string]string{
		"start": "已启动", "stop": "已停止", "die": "已退出", "destroy": "已删除",
		"create": "已创建", "rename": "已重命名", "restart": "已重启", "kill": "已强制停止",
		"pause": "已暂停", "unpause": "已恢复", "pull": "已拉取", "delete": "已删除", "remove": "已移除",
	}[action]
	if resource != "" && actionText != "" {
		if actor != "" {
			return fmt.Sprintf("%s %s %s", resource, actor, actionText)
		}
		return resource + " " + actionText
	}
	text := typ + ":" + action
	if actor != "" {
		text += " " + actor
	}
	return text
}

func eventRefreshKind(event dockerx.DockerEvent) (resourceKind, bool) {
	if !mRelevantEventAction(event.Action) {
		return 0, false
	}
	switch event.Type {
	case "container":
		return resContainers, true
	case "image":
		return resImages, true
	case "network":
		return resNetworks, true
	case "volume":
		return resVolumes, true
	default:
		return 0, false
	}
}

func mRelevantEventAction(action string) bool {
	switch action {
	case "start", "stop", "die", "destroy", "create", "rename", "restart", "kill", "pause", "unpause", "pull", "delete", "remove":
		return true
	default:
		return false
	}
}
