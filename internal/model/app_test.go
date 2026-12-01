package model

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeNotFoundErr struct {
	msg string
}

func (e fakeNotFoundErr) Error() string { return e.msg }
func (e fakeNotFoundErr) NotFound()     {}

type blockingReadCloser struct {
	closeOnce sync.Once
	closedCh  chan struct{}
}

func newBlockingReadCloser() *blockingReadCloser {
	return &blockingReadCloser{closedCh: make(chan struct{})}
}

func (b *blockingReadCloser) Read(p []byte) (int, error) {
	<-b.closedCh
	return 0, io.EOF
}

func (b *blockingReadCloser) Close() error {
	b.closeOnce.Do(func() {
		close(b.closedCh)
	})
	return nil
}

type fakeClient struct {
	mu       sync.Mutex
	endpoint string
	pingErr  error

	containers []dockerx.ContainerSummary
	listErr    error

	startErr   error
	stopErr    error
	restartErr error
	removeErr  error

	inspectDetail dockerx.ContainerDetail
	inspectErr    error

	logsTTY bool
	logsErr error

	statsErr error

	startedIDs   []string
	stoppedIDs   []string
	restartedIDs []string
	removedIDs   []string
	inspectedIDs []string

	lastLogReader   *blockingReadCloser
	lastStatsReader *blockingReadCloser

	eventsFn func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error)

	// Phase 2 resources.
	images   []dockerx.ImageSummary
	networks []dockerx.NetworkSummary
	volumes  []dockerx.VolumeSummary

	imagesErr   error
	networksErr error
	volumesErr  error

	imageRemoveErr   error
	networkRemoveErr error
	volumeRemoveErr  error

	pruneReport dockerx.PruneReport
	pruneErr    error

	pullEvents []dockerx.PullProgress
	pullErr    error

	// Phase 4A.
	systemPruneReport SystemPruneReport
	systemPruneErr    error
	systemPruneOpts   []SystemPruneOptions

	networkCreateErr error
	volumeCreateErr  error
	createdNetworks  []networkCreateCall
	createdVolumes   []volumeCreateCall

	containerCreateErr     error
	containerCreateSummary dockerx.ContainerSummary
	createdContainers      []containerCreateCall

	buildEvents []BuildProgress
	buildErr    error
	buildOpts   []ImageBuildOptions
	buildCalls  int

	tagErr   error
	tagCalls []tagCall

	diskUsageReport DiskUsageReport
	diskUsageErr    error
	diskUsageCalls  int

	// Phase 4B: exec.
	execErr          error
	execCalls        []execCall
	execSession      *fakeExecSession
	execStream       io.ReadWriteCloser
	execCommandRes   dockerx.ExecResult
	execCommandErr   error
	execCommandCalls [][]string

	removedImages    []string
	removedNetworks  []string
	removedVolumes   []string
	pullRefs         []string
	pruneCalls       []string
	listImageCalls   int
	listNetworkCalls int
	listVolumeCalls  int
	pullCancelCalls  int
	lastPullCancel   context.CancelFunc
	buildCancelCalls int
	lastBuildCancel  context.CancelFunc
}

type networkCreateCall struct {
	Name     string
	Driver   string
	Internal bool
	Labels   map[string]string
}

type volumeCreateCall struct {
	Name   string
	Driver string
	Labels map[string]string
}

type containerCreateCall struct {
	Name     string
	ImageRef string
	Options  dockerx.ContainerCreateOptions
}

type tagCall struct {
	Source string
	Target string
}

func (f *fakeClient) Ping(context.Context) error { return f.pingErr }

func (f *fakeClient) ListContainers(context.Context, bool) ([]dockerx.ContainerSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]dockerx.ContainerSummary, len(f.containers))
	copy(out, f.containers)
	return out, f.listErr
}

func (f *fakeClient) ContainerStart(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startedIDs = append(f.startedIDs, id)
	return f.startErr
}

func (f *fakeClient) ContainerStop(_ context.Context, id string, _ *int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stoppedIDs = append(f.stoppedIDs, id)
	return f.stopErr
}

func (f *fakeClient) ContainerRestart(_ context.Context, id string, _ *int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restartedIDs = append(f.restartedIDs, id)
	return f.restartErr
}

func (f *fakeClient) ContainerRemove(_ context.Context, id string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedIDs = append(f.removedIDs, id)
	return f.removeErr
}

func (f *fakeClient) ContainerInspect(_ context.Context, id string) (dockerx.ContainerDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inspectedIDs = append(f.inspectedIDs, id)
	return f.inspectDetail, f.inspectErr
}

func (f *fakeClient) ContainerLogs(_ context.Context, _ string, _ dockerx.LogOptions) (io.ReadCloser, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logsErr != nil {
		return nil, false, f.logsErr
	}
	r := newBlockingReadCloser()
	f.lastLogReader = r
	return r, f.logsTTY, nil
}

func (f *fakeClient) ContainerStats(_ context.Context, _ string, _ bool) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statsErr != nil {
		return nil, f.statsErr
	}
	r := newBlockingReadCloser()
	f.lastStatsReader = r
	return r, nil
}

func (f *fakeClient) lastLog() *blockingReadCloser {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastLogReader
}

// --- Phase 2 resource methods ---------------------------------------------

func (f *fakeClient) ListImages(context.Context) ([]dockerx.ImageSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listImageCalls++
	out := make([]dockerx.ImageSummary, len(f.images))
	copy(out, f.images)
	return out, f.imagesErr
}

func (f *fakeClient) ImageRemove(_ context.Context, id string, force, pruneChildren bool) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedImages = append(f.removedImages, id)
	if f.imageRemoveErr != nil {
		return nil, f.imageRemoveErr
	}
	return []string{id + ":deleted"}, nil
}

func (f *fakeClient) ImagePrune(context.Context) (dockerx.PruneReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneCalls = append(f.pruneCalls, "images")
	return f.pruneReport, f.pruneErr
}

func (f *fakeClient) ImagePull(_ context.Context, ref string) (<-chan dockerx.PullProgress, context.CancelFunc, error) {
	f.mu.Lock()
	f.pullRefs = append(f.pullRefs, ref)
	err := f.pullErr
	events := make([]dockerx.PullProgress, len(f.pullEvents))
	copy(events, f.pullEvents)
	f.mu.Unlock()

	if err != nil {
		return nil, nil, err
	}
	ch := make(chan dockerx.PullProgress, len(events)+1)
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	cancel := func() {
		f.mu.Lock()
		f.pullCancelCalls++
		f.mu.Unlock()
	}
	f.mu.Lock()
	f.lastPullCancel = cancel
	f.mu.Unlock()
	return ch, cancel, nil
}

func (f *fakeClient) ListNetworks(context.Context) ([]dockerx.NetworkSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listNetworkCalls++
	out := make([]dockerx.NetworkSummary, len(f.networks))
	copy(out, f.networks)
	return out, f.networksErr
}

func (f *fakeClient) NetworkRemove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedNetworks = append(f.removedNetworks, id)
	return f.networkRemoveErr
}

func (f *fakeClient) NetworkPrune(context.Context) (dockerx.PruneReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneCalls = append(f.pruneCalls, "networks")
	return f.pruneReport, f.pruneErr
}

func (f *fakeClient) ListVolumes(context.Context) ([]dockerx.VolumeSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listVolumeCalls++
	out := make([]dockerx.VolumeSummary, len(f.volumes))
	copy(out, f.volumes)
	return out, f.volumesErr
}

func (f *fakeClient) VolumeRemove(_ context.Context, name string, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedVolumes = append(f.removedVolumes, name)
	return f.volumeRemoveErr
}

func (f *fakeClient) VolumePrune(context.Context) (dockerx.PruneReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneCalls = append(f.pruneCalls, "volumes")
	return f.pruneReport, f.pruneErr
}

// --- Phase 4A methods ------------------------------------------------------

func (f *fakeClient) SystemPrune(_ context.Context, opts SystemPruneOptions) (SystemPruneReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.systemPruneOpts = append(f.systemPruneOpts, opts)
	return f.systemPruneReport, f.systemPruneErr
}

func (f *fakeClient) NetworkCreate(_ context.Context, name, driver string, internal bool, labels map[string]string) (dockerx.NetworkSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdNetworks = append(f.createdNetworks, networkCreateCall{Name: name, Driver: driver, Internal: internal, Labels: labels})
	if f.networkCreateErr != nil {
		return dockerx.NetworkSummary{}, f.networkCreateErr
	}
	return dockerx.NetworkSummary{Name: name, Driver: driver, Internal: internal}, nil
}

func (f *fakeClient) VolumeCreate(_ context.Context, name, driver string, labels map[string]string) (dockerx.VolumeSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdVolumes = append(f.createdVolumes, volumeCreateCall{Name: name, Driver: driver, Labels: labels})
	if f.volumeCreateErr != nil {
		return dockerx.VolumeSummary{}, f.volumeCreateErr
	}
	return dockerx.VolumeSummary{Name: name, Driver: driver}, nil
}

func (f *fakeClient) ContainerCreate(_ context.Context, opts dockerx.ContainerCreateOptions) (dockerx.ContainerSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdContainers = append(f.createdContainers, containerCreateCall{Name: opts.Name, ImageRef: opts.ImageRef, Options: opts})
	if f.containerCreateErr != nil {
		return dockerx.ContainerSummary{}, f.containerCreateErr
	}
	summary := f.containerCreateSummary
	if summary.ID == "" && summary.Name == "" {
		summary = dockerx.ContainerSummary{ID: "created-container-id", ShortID: "created-conta", Name: opts.Name, Image: opts.ImageRef, State: "created"}
	}
	return summary, nil
}

func (f *fakeClient) ImageBuild(_ context.Context, _ io.Reader, opts ImageBuildOptions) (<-chan BuildProgress, context.CancelFunc, error) {
	f.mu.Lock()
	f.buildCalls++
	f.buildOpts = append(f.buildOpts, opts)
	err := f.buildErr
	events := make([]BuildProgress, len(f.buildEvents))
	copy(events, f.buildEvents)
	f.mu.Unlock()

	if err != nil {
		return nil, nil, err
	}
	ch := make(chan BuildProgress, len(events)+1)
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	cancel := func() {
		f.mu.Lock()
		f.buildCancelCalls++
		f.mu.Unlock()
	}
	f.mu.Lock()
	f.lastBuildCancel = cancel
	f.mu.Unlock()
	return ch, cancel, nil
}

func (f *fakeClient) ImageTag(_ context.Context, source, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tagCalls = append(f.tagCalls, tagCall{Source: source, Target: target})
	return f.tagErr
}

func (f *fakeClient) DiskUsage(context.Context) (DiskUsageReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diskUsageCalls++
	return f.diskUsageReport, f.diskUsageErr
}

// --- Phase 4B methods ------------------------------------------------------

func (f *fakeClient) Exec(_ context.Context, containerID string, opts dockerx.ExecOptions) (dockerx.ExecSession, io.ReadWriteCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execCalls = append(f.execCalls, execCall{ContainerID: containerID, Options: opts})
	if f.execErr != nil {
		return nil, nil, f.execErr
	}
	session := f.execSession
	if session == nil {
		session = newFakeExecSession("exec-test")
	}
	stream := f.execStream
	if stream == nil {
		stream = &nopReadWriteCloser{}
	}
	return session, stream, nil
}

func (f *fakeClient) ExecCommand(_ context.Context, containerID string, opts dockerx.ExecOptions) (dockerx.ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execCommandCalls = append(f.execCommandCalls, append([]string{containerID}, opts.Cmd...))
	return f.execCommandRes, f.execCommandErr
}

func (f *fakeClient) lastStats() *blockingReadCloser {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastStatsReader
}

// Events lets the fake satisfy dockerx.Client. Tests that need a live event
// stream set eventsFn; otherwise the stream is simply empty until cancelled.
func (f *fakeClient) Events(ctx context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
	f.mu.Lock()
	fn := f.eventsFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	events := make(chan dockerx.DockerEvent)
	errs := make(chan error)
	go func() {
		<-ctx.Done()
		close(events)
		close(errs)
	}()
	return events, errs, nil
}

func (f *fakeClient) Endpoint() string { return f.endpoint }
func (f *fakeClient) Close() error     { return nil }

func sampleContainers() []dockerx.ContainerSummary {
	return []dockerx.ContainerSummary{
		{
			ID:      "111111111111abcdef",
			ShortID: "111111111111",
			Name:    "api-server",
			Image:   "golang:1.27",
			State:   "running",
			Status:  "Up 10 minutes",
			Ports:   []dockerx.PortBinding{{PublicPort: 8080, PrivatePort: 8080, Type: "tcp"}},
		},
		{
			ID:      "222222222222abcdef",
			ShortID: "222222222222",
			Name:    "worker",
			Image:   "alpine:latest",
			State:   "exited",
			Status:  "Exited (0) 2 minutes ago",
		},
	}
}

func sampleDetail() dockerx.ContainerDetail {
	return dockerx.ContainerDetail{
		ID:           "111111111111abcdef",
		ShortID:      "111111111111",
		Name:         "api-server",
		Image:        "golang:1.27",
		State:        "running",
		Status:       "Up 10 minutes",
		Created:      "2026-11-28T10:00:00Z",
		StartedAt:    "2026-11-28T10:00:02Z",
		RestartCount: 1,
		Platform:     "linux",
		Entrypoint:   "/entrypoint.sh",
		Command:      "/app/server --port=8080",
		WorkingDir:   "/app",
		Ports:        []dockerx.PortBinding{{PublicPort: 8080, PrivatePort: 8080, Type: "tcp"}},
		IPAddress:    "172.17.0.2",
		Networks:     []string{"bridge", "app-net"},
		Env:          []string{"PORT=8080", "ENV=production", "LOG_LEVEL=info"},
		Mounts: []dockerx.MountInfo{
			{Type: "bind", Source: "/host/data", Destination: "/data", Mode: "rw", RW: true},
			{Type: "volume", Source: "cfg-vol", Destination: "/etc/app", Mode: "ro", RW: false},
		},
		Labels: map[string]string{
			"app":     "dockertui",
			"version": "1.0",
		},
	}
}

func waitForReader(t *testing.T, get func() *blockingReadCloser) *blockingReadCloser {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r := get(); r != nil {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("expected stream reader to be created")
	return nil
}

func collectBatchMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			if c != nil {
				out = append(out, collectBatchMsgs(c)...)
			}
		}
		return out
	}
	return []tea.Msg{msg}
}

func TestAppProbeSuccessTransitionsToContainerList(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:   host.URL,
		containers: sampleContainers(),
	}

	m := NewApp(cfg, host, fc)
	nextModel, cmd := m.Update(probeResultMsg{err: nil})
	require.NotNil(t, cmd)
	app := nextModel.(App)
	assert.Equal(t, viewContainers, app.view)

	nextModel, _ = app.Update(containersMsg{
		containers: fc.containers,
		fetchedAt:  time.Now(),
	})
	app = nextModel.(App)
	view := app.View()
	assert.Contains(t, view, "api-server")
	assert.Contains(t, view, "worker")
	assert.Contains(t, view, "2 (1 running)")
}

func TestAppProbeFailureShowsFriendlyErrorView(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{endpoint: host.URL}

	m := NewApp(cfg, host, fc)
	m.hasSystemd = func() bool { return true }

	nextModel, cmd := m.Update(probeResultMsg{err: errors.New("connect: no such file or directory")})
	assert.Nil(t, cmd)
	app := nextModel.(App)
	assert.Equal(t, viewError, app.view)

	view := app.View()
	assert.Contains(t, view, "无法连接到 Docker Daemon")
	assert.Contains(t, view, "[r] 重试探测")
	assert.Contains(t, view, "[s] 尝试启动 dockerd")
}

func TestAppAutoStartPolicyRespectsFlagAndRemoteHost(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = true

	// Remote tcp host should never attempt local systemd start.
	remoteHost := config.HostConfig{Name: "prod", URL: "tcp://10.0.0.5:2376"}
	mRemote := NewApp(cfg, remoteHost, &fakeClient{endpoint: remoteHost.URL})
	mRemote.hasSystemd = func() bool { return true }

	nextModel, cmd := mRemote.Update(probeResultMsg{err: errors.New("dial tcp timeout")})
	assert.Nil(t, cmd)
	appRemote := nextModel.(App)
	assert.Equal(t, viewError, appRemote.view)
	assert.NotContains(t, appRemote.View(), "[s] 尝试启动 dockerd")

	// Local unix host with AutoStartDocker=true triggers start command once.
	localHost := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	mLocal := NewApp(cfg, localHost, &fakeClient{endpoint: localHost.URL})
	mLocal.hasSystemd = func() bool { return true }

	nextModel, cmd = mLocal.Update(probeResultMsg{err: errors.New("connection refused")})
	assert.NotNil(t, cmd)
	appLocal := nextModel.(App)
	assert.True(t, appLocal.autoStartTried)
}

func TestAppNavigationAndQuit(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	m := NewApp(cfg, host, &fakeClient{endpoint: host.URL})
	m.view = viewContainers
	m.containers = []dockerx.ContainerSummary{
		{ID: "1", Name: "c1", State: "running"},
		{ID: "2", Name: "c2", State: "exited"},
		{ID: "3", Name: "c3", State: "running"},
	}

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	assert.Equal(t, 1, next.(App).cursors[resContainers])

	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	assert.Equal(t, 2, next.(App).cursors[resContainers])

	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	assert.Equal(t, 0, next.(App).cursors[resContainers])

	_, cmd := next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	require.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestAppLifecycleActionsAndToast(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:   host.URL,
		containers: sampleContainers(),
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Start (s)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	require.NotNil(t, cmd)
	resMsg := cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.startedIDs)

	next, postCmd := next.Update(resMsg)
	app := next.(App)
	assert.True(t, app.toast.visible)
	assert.Contains(t, app.View(), "已启动容器 api-server")
	require.NotNil(t, postCmd)

	// Stop (S and x)
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	require.NotNil(t, cmd)
	_ = cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.stoppedIDs)

	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	require.NotNil(t, cmd)
	_ = cmd()
	assert.Len(t, fc.stoppedIDs, 2)

	// Restart (r)
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	require.NotNil(t, cmd)
	_ = cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.restartedIDs)

	// Stale toastExpireMsg should NOT hide newer toast; matching ID DOES hide toast.
	app = next.(App)
	toastID := app.toast.id
	next, _ = app.Update(toastExpireMsg{id: toastID - 1})
	assert.True(t, next.(App).toast.visible)
	next, _ = next.Update(toastExpireMsg{id: toastID})
	assert.False(t, next.(App).toast.visible)
}

func TestConfirmModalKeyIsolationAndRemove(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:   host.URL,
		containers: sampleContainers(),
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Open confirm dialog via 'd'.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	assert.Nil(t, cmd)
	app := next.(App)
	assert.True(t, app.confirm.open)
	view := app.View()
	assert.Contains(t, view, "确认删除容器")
	assert.Contains(t, view, "api-server")
	assert.Contains(t, view, "111111111111")

	// Pressing q, s, r, d, ?, j while confirm is open must be captured and do nothing.
	for _, r := range []rune{'q', 's', 'r', 'd', '?', 'j'} {
		next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		assert.Nil(t, cmd, "key %q should not emit commands while confirm is open", string(r))
		app = next.(App)
		assert.True(t, app.confirm.open)
		assert.False(t, app.help.open)
		assert.Equal(t, 0, app.cursors[resContainers])
	}
	assert.Empty(t, fc.startedIDs)
	assert.Empty(t, fc.restartedIDs)
	assert.Empty(t, fc.removedIDs)

	// Cancel via Esc.
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, cmd)
	app = next.(App)
	assert.False(t, app.confirm.open)
	assert.Empty(t, fc.removedIDs)

	// Re-open and confirm with 'y'.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	require.NotNil(t, cmd)
	app = next.(App)
	assert.False(t, app.confirm.open)
	resMsg := cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.removedIDs)

	next, _ = app.Update(resMsg)
	assert.Contains(t, next.(App).View(), "已删除容器 api-server")
}

func TestHelpOverlayCloseWithoutQuitting(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{endpoint: host.URL, containers: sampleContainers()}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Open help with '?'.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	assert.Nil(t, cmd)
	app := next.(App)
	assert.True(t, app.help.open)
	assert.Contains(t, app.View(), "快捷键帮助")

	// Other keys swallowed while open.
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	assert.Nil(t, cmd)
	assert.True(t, next.(App).help.open)
	assert.Empty(t, fc.startedIDs)

	// 'q' closes help overlay WITHOUT quitting the app.
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	assert.Nil(t, cmd)
	assert.False(t, next.(App).help.open)
	assert.Equal(t, viewContainers, next.(App).view)

	// Open again and close with Esc.
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	assert.True(t, next.(App).help.open)
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, cmd)
	assert.False(t, next.(App).help.open)
}

func TestNotFoundRecoveryFromActionAndDetail(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	nfErr := fakeNotFoundErr{msg: "No such container: missing"}
	fc := &fakeClient{
		endpoint:   host.URL,
		containers: sampleContainers(),
		startErr:   nfErr,
		inspectErr: nfErr,
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// NotFound during container action in list view -> toast + refresh.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	require.NotNil(t, cmd)
	next, postCmd := next.Update(cmd())
	app := next.(App)
	assert.True(t, app.toast.visible)
	assert.Contains(t, app.toast.message, "已不存在")
	assert.NotNil(t, postCmd)

	// NotFound during inspect in detail view -> returns to viewContainers + cancels streams + toast.
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	require.NotNil(t, cmd)
	app = next.(App)
	assert.Equal(t, viewDetail, app.view)
	logReader := waitForReader(t, fc.lastLog)

	// Deliver the inspect failure directly (the batch also contains a blocking
	// stream wait command, which must not be executed synchronously here).
	next, postCmd = app.Update(inspectResultMsg{
		id:  "111111111111abcdef",
		err: nfErr,
	})
	app = next.(App)
	assert.Equal(t, viewContainers, app.view)
	assert.Contains(t, app.toast.message, "已不存在")
	assert.NotNil(t, postCmd)

	select {
	case <-logReader.closedCh:
	case <-time.After(time.Second):
		t.Fatal("expected log stream reader to be closed on not-found recovery")
	}
}

func TestDetailViewTabsOverviewEnvMountsAndScroll(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	det := sampleDetail()
	fc := &fakeClient{
		endpoint:      host.URL,
		containers:    sampleContainers(),
		inspectDetail: det,
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Enter opens detail overview.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	app := next.(App)
	assert.Equal(t, viewDetail, app.view)
	assert.Equal(t, detailTabOverview, app.detail.tab)

	// Deliver inspect result.
	for _, msg := range collectBatchMsgs(cmd) {
		next, _ = app.Update(msg)
		app = next.(App)
	}
	view := app.View()
	assert.Contains(t, view, "api-server")
	assert.Contains(t, view, "golang:1.27")
	assert.Contains(t, view, "/entrypoint.sh")
	assert.Contains(t, view, "172.17.0.2")
	assert.Contains(t, view, "app=dockertui")

	// Switch to Env tab via '4'.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	app = next.(App)
	assert.Equal(t, detailTabEnv, app.detail.tab)
	assert.Contains(t, app.View(), "PORT=8080")
	assert.Contains(t, app.View(), "ENV=production")

	// Scroll env viewport with j/k/G/g without panic.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	app = next.(App)

	// Switch to Mounts tab via Tab.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	assert.Equal(t, detailTabMounts, app.detail.tab)
	view = app.View()
	assert.Contains(t, view, "/host/data -> /data")
	assert.Contains(t, view, "[RW]")
	assert.Contains(t, view, "[RO]")

	// Shift+Tab moves back to Env.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	assert.Equal(t, detailTabEnv, next.(App).detail.tab)
}

func TestLogsViewFollowScrollAndStaleTokenIgnored(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:      host.URL,
		containers:    sampleContainers(),
		inspectDetail: sampleDetail(),
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Open logs directly with 'l'.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	app := next.(App)
	assert.Equal(t, viewDetail, app.view)
	assert.Equal(t, detailTabLogs, app.detail.tab)
	assert.True(t, app.detail.logs.follow)
	activeGen := app.detail.logs.gen

	// Append stdout and stderr lines.
	next, _ = app.Update(logEventMsg{
		gen: activeGen,
		event: stream.LogEvent{
			Lines: []dockerx.LogLine{
				{Stream: dockerx.StreamStdout, Text: "server listening on :8080"},
				{Stream: dockerx.StreamStderr, Text: "warn: retrying connection"},
			},
		},
	})
	app = next.(App)
	view := app.View()
	assert.Contains(t, view, "[OUT]")
	assert.Contains(t, view, "server listening on :8080")
	assert.Contains(t, view, "[ERR]")
	assert.Contains(t, view, "warn: retrying connection")

	// Toggle follow off with 'f'.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	app = next.(App)
	assert.False(t, app.detail.logs.follow)

	// 'G' re-enables follow; 'g' disables follow.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	assert.True(t, next.(App).detail.logs.follow)
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	assert.False(t, next.(App).detail.logs.follow)

	// Stale logEventMsg from old generation is ignored.
	app = next.(App)
	prevLen := app.detail.logs.buffer.Len()
	next, cmd := app.Update(logEventMsg{
		gen: activeGen - 1,
		event: stream.LogEvent{
			Lines: []dockerx.LogLine{{Stream: dockerx.StreamStdout, Text: "stale line"}},
		},
	})
	assert.Nil(t, cmd)
	assert.Equal(t, prevLen, next.(App).detail.logs.buffer.Len())
	assert.NotContains(t, next.(App).View(), "stale line")
}

func TestStatsViewUpdatesAndStreamCancellation(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:      host.URL,
		containers:    sampleContainers(),
		inspectDetail: sampleDetail(),
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = fc.containers

	// Press 't' to open Stats tab directly.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	app := next.(App)
	assert.Equal(t, viewDetail, app.view)
	assert.Equal(t, detailTabStats, app.detail.tab)
	statsReader := waitForReader(t, fc.lastStats)
	statsGen := app.detail.stats.gen

	// Deliver stats sample.
	next, _ = app.Update(statsEventMsg{
		gen: statsGen,
		event: stream.StatsEvent{
			Sample: dockerx.StatsSample{
				CPUPercent:    42.5,
				MemUsageBytes: 128 * 1024 * 1024,
				MemLimitBytes: 512 * 1024 * 1024,
				MemPercent:    25.0,
				NetRxBytes:    2048,
				NetTxBytes:    4096,
				BlockRead:     1024 * 1024,
				BlockWrite:    512 * 1024,
				PIDs:          17,
				Timestamp:     time.Date(2026, 11, 28, 10, 15, 0, 0, time.UTC),
			},
		},
	})
	app = next.(App)
	view := app.View()
	assert.Contains(t, view, "42.5%")
	assert.Contains(t, view, "128.0 MiB / 512.0 MiB (25.0%)")
	assert.Contains(t, view, "2.0 KiB")
	assert.Contains(t, view, "4.0 KiB")
	assert.Contains(t, view, "17")

	// Switch to Logs tab -> stats stream MUST be cancelled immediately and log stream started.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	app = next.(App)
	assert.Equal(t, detailTabLogs, app.detail.tab)
	assert.NotEqual(t, statsGen, app.detail.stats.gen)
	logReader := waitForReader(t, fc.lastLog)

	select {
	case <-statsReader.closedCh:
	case <-time.After(time.Second):
		t.Fatal("expected stats stream reader to close when switching tabs")
	}

	// Stale statsEventMsg after switching tab is ignored.
	next, cmd := app.Update(statsEventMsg{
		gen: statsGen,
		event: stream.StatsEvent{
			Sample: dockerx.StatsSample{CPUPercent: 99.9},
		},
	})
	assert.Nil(t, cmd)
	app = next.(App)

	// Press Esc to exit detail view -> log stream MUST be cancelled immediately and view returns to containers.
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.Equal(t, viewContainers, app.view)
	assert.NotNil(t, cmd)

	select {
	case <-logReader.closedCh:
	case <-time.After(time.Second):
		t.Fatal("expected log stream reader to close when exiting detail view")
	}
}
