package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
)

// KeyMap defines navigation, container lifecycle, detail, and daemon error-recovery bindings.
type KeyMap struct {
	Up      key.Binding
	Down    key.Binding
	Top     key.Binding
	Bottom  key.Binding
	Inspect key.Binding
	Start   key.Binding
	Stop    key.Binding
	Restart key.Binding
	Remove  key.Binding
	Logs    key.Binding
	Stats   key.Binding
	Exec    key.Binding
	Follow  key.Binding
	// Compose opens the compose project overlay.
	Compose key.Binding
	// NextTab/PrevTab cycle the container-detail sub-tabs.
	NextTab key.Binding
	PrevTab key.Binding
	// NextResource/PrevResource cycle the top-level resource tabs
	// (Containers → Images → Networks → Volumes).
	NextResource key.Binding
	PrevResource key.Binding
	Filter       key.Binding
	Pull         key.Binding
	Prune        key.Binding
	Create       key.Binding
	Build        key.Binding
	Tag          key.Binding
	// Run creates a container from the selected image.
	Run          key.Binding
	DiskUsage    key.Binding
	PageUp       key.Binding
	PageDown     key.Binding
	Refresh      key.Binding
	SwitchHost   key.Binding
	EventsToggle key.Binding
	Retry        key.Binding
	StartDaemon  key.Binding
	Help         key.Binding
	Back         key.Binding
	Quit         key.Binding
}

// DefaultKeyMap returns default Phase 1 keybindings with optional config overrides.
func DefaultKeyMap(overrides map[string]string) KeyMap {
	km := KeyMap{
		Up: key.NewBinding(
			key.WithKeys("k", "up"),
			key.WithHelp("k/↑", "上移"),
		),
		Down: key.NewBinding(
			key.WithKeys("j", "down"),
			key.WithHelp("j/↓", "下移"),
		),
		Top: key.NewBinding(
			key.WithKeys("g", "home"),
			key.WithHelp("g", "顶部"),
		),
		Bottom: key.NewBinding(
			key.WithKeys("G", "end"),
			key.WithHelp("G", "底部"),
		),
		Inspect: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("Enter", "详情"),
		),
		Start: key.NewBinding(
			key.WithKeys("s"),
			key.WithHelp("s", "启动"),
		),
		Stop: key.NewBinding(
			key.WithKeys("S", "x"),
			key.WithHelp("S/x", "停止"),
		),
		Restart: key.NewBinding(
			key.WithKeys("r"),
			key.WithHelp("r", "重启"),
		),
		Remove: key.NewBinding(
			key.WithKeys("d"),
			key.WithHelp("d", "删除"),
		),
		Logs: key.NewBinding(
			key.WithKeys("l"),
			key.WithHelp("l", "日志"),
		),
		Stats: key.NewBinding(
			key.WithKeys("t"),
			key.WithHelp("t", "资源"),
		),
		Exec: key.NewBinding(
			key.WithKeys("e"),
			key.WithHelp("e", "进入容器终端"),
		),
		Follow: key.NewBinding(
			key.WithKeys("f"),
			key.WithHelp("f", "跟随日志"),
		),
		Compose: key.NewBinding(
			key.WithKeys("C"),
			key.WithHelp("C", "Compose 项目"),
		),
		NextTab: key.NewBinding(
			key.WithKeys("tab"),
			key.WithHelp("Tab", "下一标签"),
		),
		PrevTab: key.NewBinding(
			key.WithKeys("shift+tab"),
			key.WithHelp("Shift+Tab", "上一标签"),
		),
		// Resource tabs default to the same physical keys as the detail
		// sub-tabs: the active view decides which binding is consulted.
		NextResource: key.NewBinding(
			key.WithKeys("tab"),
			key.WithHelp("Tab", "下一资源"),
		),
		PrevResource: key.NewBinding(
			key.WithKeys("shift+tab"),
			key.WithHelp("Shift+Tab", "上一资源"),
		),
		Filter: key.NewBinding(
			key.WithKeys("/"),
			key.WithHelp("/", "过滤"),
		),
		Pull: key.NewBinding(
			key.WithKeys("P"),
			key.WithHelp("P", "拉取镜像"),
		),
		Prune: key.NewBinding(
			key.WithKeys("p"),
			key.WithHelp("p", "清理未使用"),
		),
		Create: key.NewBinding(
			key.WithKeys("n"),
			key.WithHelp("n", "创建资源"),
		),
		Build: key.NewBinding(
			key.WithKeys("b"),
			key.WithHelp("b", "构建镜像"),
		),
		Tag: key.NewBinding(
			key.WithKeys("T"),
			key.WithHelp("T", "镜像打标签"),
		),
		Run: key.NewBinding(
			key.WithKeys("r"),
			key.WithHelp("r", "运行镜像"),
		),
		DiskUsage: key.NewBinding(
			key.WithKeys("D"),
			key.WithHelp("D", "磁盘用量"),
		),
		PageUp: key.NewBinding(
			key.WithKeys("pgup"),
			key.WithHelp("PgUp", "上一页"),
		),
		PageDown: key.NewBinding(
			key.WithKeys("pgdown"),
			key.WithHelp("PgDn", "下一页"),
		),
		Refresh: key.NewBinding(
			key.WithKeys("R", "ctrl+r"),
			key.WithHelp("R/Ctrl+R", "刷新列表"),
		),
		SwitchHost: key.NewBinding(
			key.WithKeys("h"),
			key.WithHelp("h", "切换主机"),
		),
		EventsToggle: key.NewBinding(
			key.WithKeys("E"),
			key.WithHelp("E", "事件流开关"),
		),
		Retry: key.NewBinding(
			key.WithKeys("r"),
			key.WithHelp("r", "重试探测"),
		),
		StartDaemon: key.NewBinding(
			key.WithKeys("s"),
			key.WithHelp("s", "启动 dockerd"),
		),
		Help: key.NewBinding(
			key.WithKeys("?"),
			key.WithHelp("?", "帮助"),
		),
		Back: key.NewBinding(
			key.WithKeys("esc"),
			key.WithHelp("Esc", "返回"),
		),
		Quit: key.NewBinding(
			key.WithKeys("q", "ctrl+c"),
			key.WithHelp("q", "退出"),
		),
	}

	applyOverride(&km.Up, overrides["up"])
	applyOverride(&km.Down, overrides["down"])
	applyOverride(&km.Top, overrides["top"])
	applyOverride(&km.Bottom, overrides["bottom"])
	if v := overrides["inspect"]; strings.TrimSpace(v) != "" {
		applyOverride(&km.Inspect, v)
	} else {
		applyOverride(&km.Inspect, overrides["enter"])
	}
	applyOverride(&km.Start, overrides["start"])
	applyOverride(&km.Stop, overrides["stop"])
	applyOverride(&km.Restart, overrides["restart"])
	applyOverride(&km.Remove, overrides["remove"])
	applyOverride(&km.Logs, overrides["logs"])
	applyOverride(&km.Stats, overrides["stats"])
	applyOverride(&km.Exec, overrides["exec"])
	applyOverride(&km.Follow, overrides["follow"])
	applyOverride(&km.Compose, overrides["compose"])
	applyOverride(&km.NextTab, overrides["next_tab"])
	applyOverride(&km.PrevTab, overrides["prev_tab"])
	if v := overrides["next_resource"]; strings.TrimSpace(v) != "" {
		applyOverride(&km.NextResource, v)
	} else {
		applyOverride(&km.NextResource, overrides["next_tab"])
	}
	if v := overrides["prev_resource"]; strings.TrimSpace(v) != "" {
		applyOverride(&km.PrevResource, v)
	} else {
		applyOverride(&km.PrevResource, overrides["prev_tab"])
	}
	applyOverride(&km.Filter, overrides["filter"])
	applyOverride(&km.Pull, overrides["pull"])
	applyOverride(&km.Prune, overrides["prune"])
	applyOverride(&km.Create, overrides["create"])
	applyOverride(&km.Build, overrides["build"])
	applyOverride(&km.Tag, overrides["tag"])
	applyOverride(&km.Run, overrides["run"])
	applyOverride(&km.DiskUsage, overrides["disk_usage"])
	applyOverride(&km.PageUp, overrides["page_up"])
	applyOverride(&km.PageDown, overrides["page_down"])
	applyOverride(&km.Refresh, overrides["refresh"])
	applyOverride(&km.SwitchHost, overrides["switch_host"])
	applyOverride(&km.EventsToggle, overrides["events_toggle"])
	applyOverride(&km.Retry, overrides["retry"])
	applyOverride(&km.StartDaemon, overrides["start_daemon"])
	applyOverride(&km.Help, overrides["help"])
	applyOverride(&km.Back, overrides["back"])
	applyOverride(&km.Quit, overrides["quit"])
	return km
}

func applyOverride(b *key.Binding, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	parts := strings.Split(raw, ",")
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		if k := strings.TrimSpace(p); k != "" {
			if len([]rune(k)) > 1 {
				k = strings.ToLower(k)
			}
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		b.SetKeys(keys...)
		b.SetHelp(strings.Join(keys, "/"), b.Help().Desc)
	}
}
