// Package model implements the Bubble Tea application model and views.
package model

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/compose"
	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

type viewKind int

const (
	viewLoading viewKind = iota
	viewContainers
	viewDetail
	viewError
)

// resourceKind identifies the top-level resource tab shown in the list view.
// The numeric order mirrors ui.ResourceContainers..ui.ResourceVolumes so the
// value can be passed straight to ui.ResourceColumns.
type resourceKind int

const (
	resContainers resourceKind = iota
	resImages
	resNetworks
	resVolumes
	resCount
)

// resourceTabs holds the header labels for each resource tab.
var resourceTabs = [resCount]string{"Containers", "Images", "Networks", "Volumes"}

// resourceLabel returns the Chinese noun used in toast/confirm messages.
func (k resourceKind) label() string {
	switch k {
	case resImages:
		return "镜像"
	case resNetworks:
		return "网络"
	case resVolumes:
		return "数据卷"
	default:
		return "容器"
	}
}

func (k resourceKind) valid() bool { return k >= 0 && k < resCount }

// next returns the following tab, wrapping around.
func (k resourceKind) next() resourceKind {
	return resourceKind((int(k) + 1) % int(resCount))
}

// prev returns the preceding tab, wrapping around.
func (k resourceKind) prev() resourceKind {
	return resourceKind((int(k) - 1 + int(resCount)) % int(resCount))
}

type toastLevel int

const (
	toastInfo toastLevel = iota
	toastSuccess
	toastError
)

type toastState struct {
	id      uint64
	level   toastLevel
	message string
	visible bool
}

type probeResultMsg struct {
	hostGen uint64
	err     error
}

type containersMsg struct {
	hostGen    uint64
	containers []dockerx.ContainerSummary
	err        error
	fetchedAt  time.Time
}

type imagesMsg struct {
	hostGen   uint64
	images    []dockerx.ImageSummary
	err       error
	fetchedAt time.Time
}

type networksMsg struct {
	hostGen   uint64
	networks  []dockerx.NetworkSummary
	err       error
	fetchedAt time.Time
}

type volumesMsg struct {
	hostGen   uint64
	volumes   []dockerx.VolumeSummary
	err       error
	fetchedAt time.Time
}

// resourceActionMsg reports the outcome of a remove on any resource.
type resourceActionMsg struct {
	hostGen uint64
	kind    resourceKind
	action  string
	target  string
	display string
	refs    []string
	err     error
}

// pruneResultMsg reports the outcome of a prune on any resource.
type pruneResultMsg struct {
	hostGen uint64
	kind    resourceKind
	report  dockerx.PruneReport
	err     error
}

type tickMsg time.Time

type startDaemonFinishedMsg struct {
	hostGen uint64
	err     error
}

type inspectResultMsg struct {
	hostGen uint64
	id      string
	detail  dockerx.ContainerDetail
	err     error
}

type containerActionResultMsg struct {
	hostGen       uint64
	action        string
	containerID   string
	containerName string
	err           error
}

type toastExpireMsg struct {
	id uint64
}

// hostManager is the subset of dockerx.HostManager used by the UI. Keeping a
// small interface lets legacy construction supply no manager and makes the
// switch workflow testable without opening real Docker connections.
type hostManager interface {
	Current() (config.HostConfig, dockerx.Client)
	CurrentHost() config.HostConfig
	Switch(ctx context.Context, name string) (config.HostConfig, dockerx.Client, error)
	Hosts() []config.HostConfig
	Close() error
}

// App is the root Bubble Tea Model for dockertui.
type App struct {
	cfg         config.Config
	host        config.HostConfig
	client      dockerx.Client
	hostManager hostManager
	theme       ui.Theme
	keys        ui.KeyMap

	hostGen       uint64
	hostSwitching bool
	hostRestore   hostRestorePoint

	view       viewKind
	resource   resourceKind
	containers []dockerx.ContainerSummary
	images     []dockerx.ImageSummary
	networks   []dockerx.NetworkSummary
	volumes    []dockerx.VolumeSummary

	// cursors/offsets/loaded are indexed by resourceKind so every tab keeps its
	// own scroll position and knows whether it still needs its first fetch.
	cursors [resCount]int
	offsets [resCount]int
	loaded  [resCount]bool

	width  int
	height int

	refreshing     bool
	lastUpdated    time.Time
	probeErr       error
	startErr       error
	autoStartTried bool

	filter       string
	filterActive bool
	filterInput  textInputState

	pull pullState

	pruneModal pruneModal
	createForm createForm
	runForm    runForm
	build      buildState
	buildForm  buildForm
	diskUsage  *DiskUsageReport

	// highlightContainerID is set after a container is created from an image so
	// the next container list refresh can move the cursor onto it. It is
	// consumed (cleared) as soon as the highlight is applied.
	highlightContainerID string

	// Phase 4B: interactive exec.
	execForm   execForm
	exec       execSession
	execOutput execOutput

	// Phase 4B: compose project overlay.
	compose         composeView
	composeList     composeLister
	composeExec     composeRunFunc
	composeStartDir func() (string, error)

	// page is the pagination page per resource tab (only meaningful when the
	// filtered list exceeds paginationLimit).
	page [resCount]int

	detail     detailView
	confirm    confirmDialog
	help       helpOverlay
	resDetail  resourceDetail
	toast      toastState
	hostPicker hostPickerView

	// Event stream state. eventGen differs from hostGen because E may reconnect
	// without changing hosts, and late events from an old stream must be ignored.
	eventCh       <-chan stream.Event
	eventCancel   context.CancelFunc
	eventGen      uint64
	eventsStarted bool
	eventErr      error

	hasSystemd func() bool
}

// NewApp creates the root Bubble Tea Model using the legacy single-host API.
// No HostManager is attached, so the host picker only shows the current host.
func NewApp(cfg config.Config, host config.HostConfig, client dockerx.Client) App {
	app := newApp(cfg, host, client)
	app.hostManager = nil
	return app
}

// NewAppWithHosts creates the root model backed by a HostManager. The caller
// retains ownership of manager and closes it after the Bubble Tea program ends.
func NewAppWithHosts(cfg config.Config, manager *dockerx.HostManager) App {
	app := newApp(cfg, config.HostConfig{}, nil)
	app.hostManager = manager
	if manager != nil {
		app.host, app.client = manager.Current()
	}
	return app
}

func newApp(cfg config.Config, host config.HostConfig, client dockerx.Client) App {
	app := App{
		cfg:        cfg,
		host:       host,
		client:     client,
		theme:      ui.DefaultTheme(cfg.Theme),
		keys:       ui.DefaultKeyMap(cfg.Keybindings),
		view:       viewLoading,
		resource:   resContainers,
		width:      100,
		height:     30,
		hasSystemd: defaultHasSystemd,
	}
	app.filterInput = newTextInputState("输入过滤关键字", "/ ")
	app.pull.text = newTextInputState("镜像引用，例如 redis:7", "Pull> ")
	app.filterInput.setWidth(app.width - 8)
	app.pull.text.setWidth(app.width - 12)
	app.detail = newDetailView(app.width, app.bodyAreaHeight())
	app.execOutput.setSize(app.width, app.bodyAreaHeight())
	app.composeList = compose.List
	// composeExec stays nil in production: composeDispatch then resolves the
	// current generation through composeRunCmd. Tests set it to stub the runner.
	app.composeStartDir = os.Getwd
	return app
}

func (m *App) stopEventStream() {
	if m.eventCancel != nil {
		m.eventCancel()
		m.eventCancel = nil
	}
	m.eventCh = nil
	m.eventsStarted = false
	m.eventGen++
}

func (m *App) startEventStream() tea.Cmd {
	m.stopEventStream()
	m.eventErr = nil
	if m.client == nil {
		m.eventsStarted = false
		m.eventErr = fmt.Errorf("docker client is nil")
		return nil
	}
	ch, cancel := stream.StartEventStream(context.Background(), m.client)
	m.eventCh = ch
	m.eventCancel = cancel
	m.eventsStarted = true
	return waitNextEventCmd(m.eventGen, m.hostGen, ch)
}

func (m App) staleHostGen(gen uint64) bool {
	return gen != 0 && gen != m.hostGen
}

func (m App) eventStale(msg eventStreamMsg) bool {
	return (msg.hostGen != 0 && msg.hostGen != m.hostGen) || (msg.eventGen != 0 && msg.eventGen != m.eventGen)
}

// Init starts the initial daemon probe.
func (m App) Init() tea.Cmd {
	return m.probeDaemonCmd()
}

// Update handles incoming Bubble Tea messages and schedules async commands.
func (m App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.filterInput.setWidth(m.width - 8)
		m.pull.text.setWidth(m.width - 12)
		m.adjustOffset()
		m.detail.setSize(m.width, m.bodyAreaHeight())
		m.execOutput.setSize(m.width, m.bodyAreaHeight())
		return m, nil

	case probeResultMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		return m.handleProbeResult(msg)

	case hostSwitchResultMsg:
		return m.handleHostSwitchResult(msg)

	case eventStreamMsg:
		return m.handleEventStreamMsg(msg)

	case startDaemonFinishedMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if msg.err != nil {
			m.startErr = msg.err
			m.view = viewError
			return m, nil
		}
		m.startErr = nil
		m.view = viewLoading
		return m, m.pollDaemonReadyCmd()

	case containersMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if msg.err != nil {
			m.detail.stopStreams()
			m.probeErr = msg.err
			m.view = viewError
			return m, nil
		}
		m.containers = msg.containers
		m.loaded[resContainers] = true
		m.applyContainerHighlight()
		return m.finishListFetch(resContainers, msg.fetchedAt)

	case imagesMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if msg.err != nil {
			return m.listFetchFailed(resImages, msg.err)
		}
		m.images = msg.images
		m.loaded[resImages] = true
		return m.finishListFetch(resImages, msg.fetchedAt)

	case networksMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if msg.err != nil {
			return m.listFetchFailed(resNetworks, msg.err)
		}
		m.networks = msg.networks
		m.loaded[resNetworks] = true
		return m.finishListFetch(resNetworks, msg.fetchedAt)

	case volumesMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if msg.err != nil {
			return m.listFetchFailed(resVolumes, msg.err)
		}
		m.volumes = msg.volumes
		m.loaded[resVolumes] = true
		return m.finishListFetch(resVolumes, msg.fetchedAt)

	case resourceActionMsg:
		return m.handleResourceAction(msg)

	case pruneResultMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		return m.handlePruneResult(msg)

	case inspectResultMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		if m.view != viewDetail || msg.id != m.detail.containerID {
			return m, nil
		}
		if msg.err != nil {
			if dockerx.IsNotFound(msg.err) {
				m.detail.stopStreams()
				m.view = viewContainers
				m.refreshing = true
				toastCmd := m.setToast(toastInfo, "容器已不存在，已返回容器列表")
				return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
			}
			m.detail.inspectLoading = false
			m.detail.inspectErr = msg.err
			m.detail.syncContent(m.theme)
			return m.toastModel(toastError, fmt.Sprintf("获取详情失败: %v", msg.err))
		}
		m.detail.setDetail(msg.detail, m.theme)
		return m, nil

	case containerActionResultMsg:
		return m.handleActionResult(msg)

	case logEventMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		nextCmd, err := m.detail.logs.handleEvent(msg, m.theme)
		if err != nil && dockerx.IsNotFound(err) && m.view == viewDetail {
			m.detail.stopStreams()
			m.view = viewContainers
			m.refreshing = true
			toastCmd := m.setToast(toastInfo, "容器已不存在，已返回容器列表")
			return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
		}
		return m, nextCmd

	case statsEventMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		nextCmd, err := m.detail.stats.handleEvent(msg)
		if err != nil && dockerx.IsNotFound(err) && m.view == viewDetail {
			m.detail.stopStreams()
			m.view = viewContainers
			m.refreshing = true
			toastCmd := m.setToast(toastInfo, "容器已不存在，已返回容器列表")
			return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
		}
		return m, nextCmd

	case pullStartedMsg:
		if m.staleHostGen(msg.hostGen) {
			if msg.stop != nil {
				msg.stop()
			}
			return m, nil
		}
		return m.handlePullStarted(msg)

	case pullProgressMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		return m.handlePullProgress(msg)

	case toastExpireMsg:
		if msg.id == m.toast.id {
			m.toast.visible = false
			if m.view == viewDetail {
				m.detail.setSize(m.width, m.bodyAreaHeight())
			}
		}
		return m, nil

	case systemPruneResultMsg:
		return m.handleSystemPruneResult(msg)

	case createResultMsg:
		return m.handleCreateResult(msg)

	case runResultMsg:
		return m.handleRunResult(msg)

	case buildStartedMsg:
		if m.staleHostGen(msg.hostGen) {
			if msg.stop != nil {
				msg.stop()
			}
			return m, nil
		}
		return m.handleBuildStarted(msg)

	case buildProgressMsg:
		if m.staleHostGen(msg.hostGen) {
			return m, nil
		}
		return m.handleBuildProgress(msg)

	case tagResultMsg:
		return m.handleTagResult(msg)

	case execShellReadyMsg:
		return m.handleExecShellReady(msg)

	case execFinishedMsg:
		return m.handleExecFinished(msg)

	case diskUsageResultMsg:
		return m.handleDiskUsageResult(msg)

	case composeListMsg:
		return m.handleComposeList(msg)

	case composeDoneMsg:
		return m.handleComposeDone(msg)

	case tea.MouseMsg:
		return m.handleMouseMsg(msg)

	case tickMsg:
		if m.view != viewContainers && m.view != viewDetail {
			return m, nil
		}
		cmds := []tea.Cmd{m.tickCmd()}
		if m.view == viewContainers && !m.refreshing {
			m.refreshing = true
			cmds = append(cmds, m.fetchCurrentCmd())
		}
		return m, tea.Batch(cmds...)

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m App) handleProbeResult(msg probeResultMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		endpoint := m.host.URL
		if m.client != nil && m.client.Endpoint() != "" {
			endpoint = m.client.Endpoint()
		}
		if m.cfg.AutoStartDocker && !m.autoStartTried && canOfferSystemdStart(endpoint, m.hasSystemd()) {
			m.autoStartTried = true
			m.probeErr = msg.err
			return m, m.startDaemonCmd()
		}
		m.probeErr = msg.err
		m.view = viewError
		return m, nil
	}

	m.probeErr = nil
	m.startErr = nil
	m.view = viewContainers
	m.resource = resContainers
	m.refreshing = true
	eventCmd := m.startEventStream()
	return m, tea.Batch(eventCmd, m.fetchContainersCmd(), m.tickCmd())
}

// finishListFetch clears the in-flight flag (only for the visible resource) and
// re-clamps the cursor against the filtered list.
func (m App) finishListFetch(kind resourceKind, fetchedAt time.Time) (tea.Model, tea.Cmd) {
	if kind != m.resource {
		return m, nil
	}
	m.refreshing = false
	m.lastUpdated = fetchedAt
	m.clampCursor()
	return m, nil
}

// listFetchFailed surfaces a non-fatal list error as a toast. Unlike containers,
// images/networks/volumes failures must not tear down the whole TUI.
func (m App) listFetchFailed(kind resourceKind, err error) (tea.Model, tea.Cmd) {
	if kind == m.resource {
		m.refreshing = false
	}
	return m.toastModel(toastError, fmt.Sprintf("加载%s列表失败: %v", kind.label(), err))
}

func (m App) handleResourceAction(msg resourceActionMsg) (tea.Model, tea.Cmd) {
	name := msg.display
	if name == "" {
		name = msg.target
	}

	if msg.err != nil {
		toastCmd := m.setToast(toastError, fmt.Sprintf("%s失败 (%s): %v", actionDisplayName(msg.action), name, msg.err))
		if msg.kind != m.resource {
			return m, toastCmd
		}
		m.refreshing = true
		return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
	}

	var text string
	switch {
	case msg.kind == resImages && msg.action == "remove" && len(msg.refs) > 0:
		text = fmt.Sprintf("已删除镜像 %s（%d 个引用）", name, len(msg.refs))
	default:
		text = fmt.Sprintf("已%s%s %s", actionDisplayName(msg.action), msg.kind.label(), name)
	}
	toastCmd := m.setToast(toastSuccess, text)

	if msg.kind != m.resource {
		return m, toastCmd
	}
	m.refreshing = true
	return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
}

func (m App) handlePruneResult(msg pruneResultMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		toastCmd := m.setToast(toastError, fmt.Sprintf("清理%s失败: %v", msg.kind.label(), msg.err))
		if msg.kind != m.resource {
			return m, toastCmd
		}
		m.refreshing = true
		return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
	}

	text := fmt.Sprintf("已清理 %d 个%s，释放 %s",
		msg.report.ItemsDeleted,
		msg.kind.label(),
		ui.FormatBytes(msg.report.SpaceReclaimed),
	)
	toastCmd := m.setToast(toastSuccess, text)
	if msg.kind != m.resource {
		return m, toastCmd
	}
	m.refreshing = true
	return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
}

func (m App) handleActionResult(msg containerActionResultMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		if dockerx.IsNotFound(msg.err) {
			if m.view == viewDetail && m.detail.containerID == msg.containerID {
				m.detail.stopStreams()
				m.view = viewContainers
			}
			m.refreshing = true
			toastCmd := m.setToast(toastInfo, fmt.Sprintf("容器 %s 已不存在，正在刷新列表", msg.containerName))
			return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
		}
		toastCmd := m.setToast(toastError, fmt.Sprintf("%s失败 (%s): %v", actionDisplayName(msg.action), msg.containerName, msg.err))
		return m, toastCmd
	}

	toastCmd := m.setToast(toastSuccess, fmt.Sprintf("已%s容器 %s", actionDisplayName(msg.action), msg.containerName))
	m.refreshing = true
	cmds := []tea.Cmd{toastCmd, m.fetchContainersCmd()}

	if m.view == viewDetail && m.detail.containerID == msg.containerID {
		if msg.action == "remove" {
			m.detail.stopStreams()
			m.view = viewContainers
		} else {
			return m, inspectContainerCmdHost(m.client, m.hostGen, msg.containerID)
		}
	}

	return m, tea.Batch(cmds...)
}

func (m App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Ctrl+C remains available even when a modal owns all other keys.
	if msg.Type == tea.KeyCtrlC {
		m.stopEventStream()
		m.detail.stopStreams()
		m.pull.stop()
		m.build.stop()
		return m, tea.Quit
	}

	// Modal key isolation, in overlay precedence order: confirm dialog, help,
	// read-only resource detail, filter input, pull prompt. Each owns ALL keys
	// while it is open so no global shortcut can fire underneath.
	if m.hostPicker.open {
		return m.handleHostPickerKey(msg)
	}

	if m.pruneModal.open {
		return m.handleSystemPruneKey(msg)
	}

	if m.createForm.open {
		return m.handleCreateFormKey(msg)
	}

	if m.runForm.open {
		return m.handleRunFormKey(msg)
	}

	if m.buildForm.open {
		return m.handleBuildFormKey(msg)
	}

	if m.execForm.open {
		return m.handleExecFormKey(msg)
	}

	if m.execOutput.open {
		m.execOutput.handleKey(msg, m.keys)
		return m, nil
	}

	if m.confirm.open {
		// Snapshot the dialog fields BEFORE handleKey runs: confirming closes the
		// dialog, and close() resets kind to resContainers. Reading after the call
		// would make every image/network/volume prune act on containers.
		action := m.confirm.action
		kind := m.confirm.kind
		targetID := m.confirm.targetID
		targetName := m.confirm.targetName
		confirmed, _ := m.confirm.handleKey(msg)
		if confirmed {
			return m, m.confirmActionCmd(kind, action, targetID, targetName)
		}
		return m, nil
	}

	if m.help.open {
		m.help.handleKey(msg, m.keys)
		return m, nil
	}

	if m.compose.open {
		return m.handleComposeKey(msg)
	}

	if key.Matches(msg, m.keys.SwitchHost) {
		return m.openHostPicker()
	}
	if key.Matches(msg, m.keys.EventsToggle) {
		return m.toggleEvents()
	}

	if m.resDetail.open {
		m.resDetail.handleKey(msg)
		return m, nil
	}

	if m.filterActive {
		return m.handleFilterKey(msg)
	}

	if m.pull.promptOpen {
		return m.handlePullPromptKey(msg)
	}

	if key.Matches(msg, m.keys.Help) {
		m.help.toggle()
		return m, nil
	}

	switch m.view {
	case viewLoading:
		if key.Matches(msg, m.keys.Quit) {
			m.stopEventStream()
			return m, tea.Quit
		}

	case viewError:
		if key.Matches(msg, m.keys.Quit) {
			m.stopEventStream()
			return m, tea.Quit
		}
		if key.Matches(msg, m.keys.Retry) {
			m.view = viewLoading
			m.startErr = nil
			return m, m.probeDaemonCmd()
		}
		endpoint := m.host.URL
		if m.client != nil && m.client.Endpoint() != "" {
			endpoint = m.client.Endpoint()
		}
		if key.Matches(msg, m.keys.StartDaemon) && canOfferSystemdStart(endpoint, m.hasSystemd()) {
			m.startErr = nil
			return m, m.startDaemonCmd()
		}

	case viewContainers:
		return m.handleListKey(msg)

	case viewDetail:
		return m.handleDetailKey(msg)
	}

	return m, nil
}

func (m App) handleDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.Back) || msg.String() == "q" {
		m.detail.stopStreams()
		m.view = viewContainers
		m.refreshing = true
		return m, m.fetchCurrentCmd()
	}

	switch {
	case key.Matches(msg, m.keys.Refresh):
		m.detail.inspectLoading = true
		return m, tea.Batch(inspectContainerCmdHost(m.client, m.hostGen, m.detail.containerID), m.fetchContainersCmd())
	case key.Matches(msg, m.keys.Start):
		return m, containerActionCmdHost(m.client, m.hostGen, "start", m.detail.containerID, m.detail.containerName)
	case key.Matches(msg, m.keys.Stop):
		return m, containerActionCmdHost(m.client, m.hostGen, "stop", m.detail.containerID, m.detail.containerName)
	case key.Matches(msg, m.keys.Restart):
		return m, containerActionCmdHost(m.client, m.hostGen, "restart", m.detail.containerID, m.detail.containerName)
	case key.Matches(msg, m.keys.Remove):
		m.confirm.openRemoveContainer(m.detail.containerID, m.detail.containerName, m.detail.shortID)
		return m, nil
	case key.Matches(msg, m.keys.Exec):
		c := dockerx.ContainerSummary{ID: m.detail.containerID, Name: m.detail.containerName, ShortID: m.detail.shortID}
		if m.detail.hasDetail {
			c.State = m.detail.detail.State
		}
		return m.openExecPromptFor(c)
	}

	cmd := m.detail.handleKeyHost(msg, m.keys, m.client, m.hostGen)
	return m, cmd
}

// handleListKey dispatches list-view keys for the active resource tab.
func (m App) handleListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Pagination: when the filtered list exceeds one page, j/k/g/G stay within
	// the current window; PgUp/PgDn change pages. In single-page mode j/k/g/G
	// keep their original continuous behavior.
	if m.paged() {
		switch {
		case key.Matches(msg, m.keys.PageUp):
			m.pageUp()
			return m, nil
		case key.Matches(msg, m.keys.PageDown):
			m.pageDown()
			return m, nil
		}
	}

	switch {
	case key.Matches(msg, m.keys.Quit):
		m.stopEventStream()
		m.pull.stop()
		m.build.stop()
		return m, tea.Quit
	case key.Matches(msg, m.keys.NextResource):
		return m.switchResource(m.resource.next())
	case key.Matches(msg, m.keys.PrevResource):
		return m.switchResource(m.resource.prev())
	case key.Matches(msg, m.keys.Up):
		if m.paged() {
			m.moveCursorWindow(-1)
		} else {
			m.moveCursor(-1)
		}
		return m, nil
	case key.Matches(msg, m.keys.Down):
		if m.paged() {
			m.moveCursorWindow(1)
		} else {
			m.moveCursor(1)
		}
		return m, nil
	case key.Matches(msg, m.keys.Top):
		if m.paged() {
			m.setCursor(m.pageStart())
		} else {
			m.setCursor(0)
		}
		return m, nil
	case key.Matches(msg, m.keys.Bottom):
		if m.paged() {
			m.setCursor(m.pageEnd() - 1)
		} else if n := m.itemCount(); n > 0 {
			m.setCursor(n - 1)
		}
		return m, nil
	case key.Matches(msg, m.keys.Filter):
		return m.openFilter()
	case key.Matches(msg, m.keys.Refresh):
		if !m.refreshing {
			m.refreshing = true
			return m, m.fetchCurrentCmd()
		}
		return m, nil
	case key.Matches(msg, m.keys.Inspect):
		return m.openSelected()
	case key.Matches(msg, m.keys.Prune):
		return m.requestPrune()
	case key.Matches(msg, m.keys.Pull):
		return m.requestPull()
	case key.Matches(msg, m.keys.Create):
		return m.requestCreate()
	case key.Matches(msg, m.keys.Build):
		return m.requestBuild()
	case key.Matches(msg, m.keys.Tag):
		return m.requestTag()
	case key.Matches(msg, m.keys.DiskUsage):
		return m.requestDiskUsage()
	case key.Matches(msg, m.keys.Remove):
		return m.requestRemove()
	case key.Matches(msg, m.keys.Logs):
		if m.resource != resContainers {
			return m.toastModel(toastInfo, "仅容器支持此操作")
		}
		return m.openSelectedDetail(detailTabLogs)
	case key.Matches(msg, m.keys.Stats):
		if m.resource != resContainers {
			return m.toastModel(toastInfo, "仅容器支持此操作")
		}
		return m.openSelectedDetail(detailTabStats)
	case key.Matches(msg, m.keys.Exec):
		return m.openExecPrompt()
	case key.Matches(msg, m.keys.Start):
		return m.containerLifecycleKey("start")
	case key.Matches(msg, m.keys.Stop):
		return m.containerLifecycleKey("stop")
	// `r` is shared: it runs the selected image on the Images tab and restarts
	// the selected container everywhere else. requestRun toasts a hint when it
	// is reached on a tab that cannot run images (e.g. a custom run key).
	case key.Matches(msg, m.keys.Run) && (m.resource == resImages || !key.Matches(msg, m.keys.Restart)):
		return m.requestRun()
	case key.Matches(msg, m.keys.Restart):
		return m.containerLifecycleKey("restart")
	case key.Matches(msg, m.keys.Compose):
		return m.openComposeView()
	}
	return m, nil
}

// containerLifecycleKey starts/stops/restarts the selected container, or emits
// a toast on tabs where the action does not apply.
func (m App) containerLifecycleKey(action string) (tea.Model, tea.Cmd) {
	if m.resource != resContainers {
		return m.toastModel(toastInfo, "仅容器支持此操作")
	}
	c, ok := m.selectedContainer()
	if !ok {
		return m, nil
	}
	return m, containerActionCmdHost(m.client, m.hostGen, action, c.ID, c.Name)
}

// switchResource moves to the next/previous tab, cancelling any image pull when
// leaving the Images tab and loading the target resource on first visit.
func (m App) switchResource(target resourceKind) (tea.Model, tea.Cmd) {
	if !target.valid() || target == m.resource {
		return m, nil
	}

	// Leaving Images: a running pull must not keep streaming behind the scenes.
	if m.resource == resImages {
		m.pull.stop()
	}
	m.pull.promptOpen = false

	m.resource = target
	// A filter belongs to the list it was typed in; carrying it across tabs is
	// confusing because the matched fields differ per resource.
	m.filter = ""
	m.filterActive = false
	m.filterInput.setValue("")

	m.clampCursor()

	if m.loaded[target] {
		m.refreshing = false
		return m, nil
	}
	m.refreshing = true
	return m, m.fetchCurrentCmd()
}

// openSelected opens the container detail view, or a read-only overlay for the
// currently selected image/network/volume.
func (m App) openSelected() (tea.Model, tea.Cmd) {
	switch m.resource {
	case resContainers:
		return m.openSelectedDetail(detailTabOverview)
	case resImages:
		if img, ok := m.selectedImage(); ok {
			m.resDetail.openImage(img)
		}
	case resNetworks:
		if nw, ok := m.selectedNetwork(); ok {
			m.resDetail.openNetwork(nw)
		}
	case resVolumes:
		if vol, ok := m.selectedVolume(); ok {
			m.resDetail.openVolume(vol)
		}
	}
	return m, nil
}

func (m App) openSelectedDetail(tab detailTab) (tea.Model, tea.Cmd) {
	c, ok := m.selectedContainer()
	if !ok {
		return m, nil
	}
	m.view = viewDetail
	m.detail.setSize(m.width, m.bodyAreaHeight())
	cmd := m.detail.openHost(c, tab, m.client, m.hostGen, m.theme)
	return m, cmd
}

// View renders the active view along with header, optional toast/overlays, and status bar.
func (m App) View() string {
	var body string
	switch {
	case m.execForm.open:
		body = m.renderExecFormView(m.width, m.bodyAreaHeight())
	case m.execOutput.open:
		body = m.execOutput.View(m.theme)
	case m.runForm.open:
		body = m.runForm.View(m.width, m.bodyAreaHeight(), m.theme)
	case m.pruneModal.open:
		body = m.pruneModal.View(m.width, m.bodyAreaHeight(), m.theme)
	case m.confirm.open:
		body = m.confirm.View(m.width, m.bodyAreaHeight(), m.theme)
	case m.help.open:
		body = m.help.View(m.width, m.bodyAreaHeight(), m.keys, m.theme)
	case m.resDetail.open:
		body = m.resDetail.View(m.width, m.bodyAreaHeight(), m.theme)
	case m.hostPicker.open:
		body = m.hostPickerView(m.width, m.bodyAreaHeight(), m.theme)
	case m.compose.open:
		body = m.compose.View(m.width, m.bodyAreaHeight(), m.theme)
	case m.view == viewLoading:
		body = m.theme.Hint.Padding(1, 1).Render("正在连接 Docker daemon...")
	case m.view == viewError:
		body = m.renderErrorView()
	case m.view == viewDetail:
		body = m.detail.View(m.theme)
	default:
		body = m.renderResourceList()
	}

	header := m.renderHeader()
	toast := m.renderToast()
	status := m.renderStatusBar()

	footer := status
	if toast != "" {
		footer = toast + "\n" + status
	}

	// Pad body vertically so footer stays anchored near the bottom.
	usedLines := strings.Count(header, "\n") + 1 + 1 + strings.Count(body, "\n") + 1 + strings.Count(footer, "\n") + 1
	pad := ""
	if m.height > usedLines {
		pad = strings.Repeat("\n", m.height-usedLines)
	}

	return header + "\n\n" + body + pad + "\n" + footer
}

func (m App) bodyAreaHeight() int {
	h := m.height - 4
	if m.toast.visible {
		h--
	}
	if h < 5 {
		return 5
	}
	return h
}

func (m App) tableBodyHeight() int {
	// Reserve lines for header, blank separator, table header, and bottom status bar.
	h := m.height - 6
	if m.toast.visible {
		h--
	}
	h -= m.listExtraLines()
	if h < 5 {
		return 5
	}
	return h
}

// listExtraLines counts the prompt/status lines rendered above the table.
func (m App) listExtraLines() int {
	extra := 0
	if m.filterActive || m.filter != "" {
		extra++
	}
	if m.createForm.open {
		extra += 4 // title + name + driver + hint (network also has internal)
		if m.createForm.kind == createNetwork {
			extra++
		}
	}
	if m.resource == resImages && (m.pull.promptOpen || m.pull.active || m.build.active || m.buildForm.open) {
		extra++
		if m.buildForm.open && m.buildForm.kind == buildFormBuild {
			extra += 2 // title + field1 + field2 + hint ≈ 4 lines total
		}
	}
	return extra
}

func (m *App) setToast(level toastLevel, message string) tea.Cmd {
	m.toast.id++
	id := m.toast.id
	m.toast.level = level
	m.toast.message = message
	m.toast.visible = true
	if m.view == viewDetail {
		m.detail.setSize(m.width, m.bodyAreaHeight())
	}
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return toastExpireMsg{id: id}
	})
}

// toastModel applies a toast and returns the *updated* model together with the
// expiry command. Writing `return m, m.setToast(...)` would hand back the
// pre-mutation copy, because Go evaluates the model operand before the call.
func (m App) toastModel(level toastLevel, message string) (tea.Model, tea.Cmd) {
	cmd := m.setToast(level, message)
	return m, cmd
}

func (m *App) cursor() int     { return m.cursors[m.resource] }
func (m *App) offset() int     { return m.offsets[m.resource] }
func (m *App) setOffset(v int) { m.offsets[m.resource] = v }

func (m *App) setCursor(v int) {
	m.cursors[m.resource] = v
	m.adjustOffset()
}

func (m *App) moveCursor(delta int) {
	if m.itemCount() == 0 {
		m.cursors[m.resource] = 0
		m.offsets[m.resource] = 0
		return
	}
	m.cursors[m.resource] += delta
	m.clampCursor()
}

// clampCursor keeps the cursor inside the *filtered* list of the active
// resource and re-derives the scroll offset.
func (m *App) clampCursor() {
	m.clampPage()
	n := m.itemCount()
	if n == 0 {
		m.cursors[m.resource] = 0
		m.offsets[m.resource] = 0
		return
	}
	if m.cursors[m.resource] < 0 {
		m.cursors[m.resource] = 0
	}
	if m.cursors[m.resource] >= n {
		m.cursors[m.resource] = n - 1
	}
	m.adjustOffset()
}

// applyContainerHighlight moves the container cursor onto highlightContainerID
// and consumes it. It runs right after the container list is replaced, before
// the cursor is clamped, so the new container is selected and scrolled into
// view. A missing ID (list not yet refreshed) simply drops the highlight.
func (m *App) applyContainerHighlight() {
	id := m.highlightContainerID
	if id == "" {
		return
	}
	// A container list can arrive before the view switches to the containers
	// tab (e.g. a refresh that was already in flight). Keep the request pending
	// instead of dropping it silently; the next list received while the
	// containers tab is active applies it.
	if m.resource != resContainers {
		return
	}
	m.highlightContainerID = ""
	for i, c := range m.filteredContainers() {
		if c.ID != id {
			continue
		}
		m.cursors[resContainers] = i
		m.page[resContainers] = i / paginationLimit
		m.adjustOffset()
		return
	}
}

func (m *App) adjustOffset() {
	bodyH := m.tableBodyHeight()
	cursor := m.cursor()
	offset := m.offset()
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+bodyH {
		offset = cursor - bodyH + 1
	}
	if offset < 0 {
		offset = 0
	}
	m.setOffset(offset)
}

func (m App) probeDaemonCmd() tea.Cmd {
	cli := m.client
	hostGen := m.hostGen
	return func() tea.Msg {
		if cli == nil {
			return probeResultMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return probeResultMsg{hostGen: hostGen, err: cli.Ping(ctx)}
	}
}

func (m App) pollDaemonReadyCmd() tea.Cmd {
	cli := m.client
	hostGen := m.hostGen
	return func() tea.Msg {
		if cli == nil {
			return probeResultMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		var lastErr error
		for i := 0; i < 10; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			lastErr = cli.Ping(ctx)
			cancel()
			if lastErr == nil {
				return probeResultMsg{hostGen: hostGen, err: nil}
			}
			time.Sleep(500 * time.Millisecond)
		}
		return probeResultMsg{hostGen: hostGen, err: fmt.Errorf("dockerd 启动后仍未就绪: %w", lastErr)}
	}
}

// fetchCurrentCmd reloads the list of the active resource tab.
func (m App) fetchCurrentCmd() tea.Cmd {
	return fetchResourceCmd(m.client, m.hostGen, m.resource)
}

// fetchResourceCmd reloads a specific resource regardless of the active tab.
func fetchResourceCmd(cli dockerx.Client, hostGen uint64, kind resourceKind) tea.Cmd {
	switch kind {
	case resImages:
		return fetchImagesCmdHost(cli, hostGen)
	case resNetworks:
		return fetchNetworksCmdHost(cli, hostGen)
	case resVolumes:
		return fetchVolumesCmdHost(cli, hostGen)
	default:
		return fetchContainersCmdHost(cli, hostGen)
	}
}

func (m App) fetchContainersCmd() tea.Cmd {
	return fetchContainersCmdHost(m.client, m.hostGen)
}

func fetchContainersCmdHost(cli dockerx.Client, hostGen uint64) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return containersMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		list, err := cli.ListContainers(ctx, true)
		return containersMsg{hostGen: hostGen,
			containers: list,
			err:        err,
			fetchedAt:  time.Now(),
		}
	}
}

func fetchImagesCmdHost(cli dockerx.Client, hostGen uint64) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return imagesMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := cli.ListImages(ctx)
		return imagesMsg{hostGen: hostGen, images: list, err: err, fetchedAt: time.Now()}
	}
}

func fetchNetworksCmdHost(cli dockerx.Client, hostGen uint64) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return networksMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := cli.ListNetworks(ctx)
		return networksMsg{hostGen: hostGen, networks: list, err: err, fetchedAt: time.Now()}
	}
}

func fetchVolumesCmdHost(cli dockerx.Client, hostGen uint64) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return volumesMsg{hostGen: hostGen, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := cli.ListVolumes(ctx)
		return volumesMsg{hostGen: hostGen, volumes: list, err: err, fetchedAt: time.Now()}
	}
}

func inspectContainerCmdHost(cli dockerx.Client, hostGen uint64, id string) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return inspectResultMsg{hostGen: hostGen, id: id, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		detail, err := cli.ContainerInspect(ctx, id)
		return inspectResultMsg{hostGen: hostGen, id: id, detail: detail, err: err}
	}
}

func containerActionCmdHost(cli dockerx.Client, hostGen uint64, action, id, name string) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return containerActionResultMsg{hostGen: hostGen,
				action:        action,
				containerID:   id,
				containerName: name,
				err:           fmt.Errorf("docker client is nil"),
			}
		}
		timeout := 15 * time.Second
		if action == "stop" || action == "restart" {
			timeout = 30 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		var err error
		switch action {
		case "start":
			err = cli.ContainerStart(ctx, id)
		case "stop":
			err = cli.ContainerStop(ctx, id, nil)
		case "restart":
			err = cli.ContainerRestart(ctx, id, nil)
		case "remove":
			err = cli.ContainerRemove(ctx, id, false)
		default:
			err = fmt.Errorf("unknown action: %s", action)
		}

		return containerActionResultMsg{hostGen: hostGen,
			action:        action,
			containerID:   id,
			containerName: name,
			err:           err,
		}
	}
}

func actionDisplayName(action string) string {
	switch action {
	case "start":
		return "启动"
	case "stop":
		return "停止"
	case "restart":
		return "重启"
	case "remove":
		return "删除"
	case "prune":
		return "清理"
	case "pull":
		return "拉取"
	default:
		return action
	}
}

func (m App) tickCmd() tea.Cmd {
	interval := m.cfg.RefreshInterval
	if interval < config.MinRefreshInterval {
		interval = config.DefaultRefreshInterval
	}
	return tea.Tick(interval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m App) startDaemonCmd() tea.Cmd {
	hostGen := m.hostGen
	cmd := exec.Command("sudo", "systemctl", "start", "docker")
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return startDaemonFinishedMsg{hostGen: hostGen, err: err}
	})
}

func canOfferSystemdStart(endpoint string, hasSystemd bool) bool {
	if !hasSystemd {
		return false
	}
	return endpoint == "" || strings.HasPrefix(endpoint, "unix://")
}

func defaultHasSystemd() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}
