// Phase 3 QA edge tests for host switching and the event stream: Close racing
// in-flight client construction, stale hostGen/eventGen isolation,
// failed-switch restore, and event toast/refresh semantics.
package model

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type qaHostManager struct {
	mu       sync.Mutex
	hosts    []config.HostConfig
	current  string
	clients  map[string]dockerx.Client
	switches int
	closed   bool
}

func newQaHostManager(hosts []config.HostConfig, current string, clients map[string]dockerx.Client) *qaHostManager {
	return &qaHostManager{hosts: hosts, current: current, clients: clients}
}

func (q *qaHostManager) Current() (config.HostConfig, dockerx.Client) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, h := range q.hosts {
		if h.Name == q.current {
			return h, q.clients[h.Name]
		}
	}
	return config.HostConfig{Name: q.current}, nil
}

func (q *qaHostManager) CurrentHost() config.HostConfig {
	host, _ := q.Current()
	return host
}

func (q *qaHostManager) Switch(_ context.Context, name string) (config.HostConfig, dockerx.Client, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, h := range q.hosts {
		if h.Name == name {
			cli := q.clients[name]
			if cli == nil {
				return config.HostConfig{}, nil, errDial("no client for " + name)
			}
			q.current = name
			q.switches++
			return h, cli, nil
		}
	}
	return config.HostConfig{}, nil, errDial("no such host " + name)
}

func (q *qaHostManager) Hosts() []config.HostConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]config.HostConfig(nil), q.hosts...)
}

func (q *qaHostManager) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	return nil
}

func qaSwitchKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func newQaAppWithManager(t *testing.T, clients map[string]dockerx.Client) (App, *qaHostManager) {
	t.Helper()
	cfg := config.Default()
	cfg.AutoStartDocker = false
	mgr := newQaHostManager([]config.HostConfig{
		{Name: "local", URL: "unix:///var/run/docker.sock"},
		{Name: "prod", URL: "tcp://10.0.0.5:2376"},
	}, "local", clients)
	app := NewApp(cfg, mgr.Hosts()[0], clients["local"])
	app.hostManager = mgr
	return app, mgr
}

func TestQAPhase3HostPickerSingleHostEnter(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	mgr := newQaHostManager([]config.HostConfig{{Name: "only", URL: "unix:///x"}}, "only",
		map[string]dockerx.Client{"only": &fakeClient{endpoint: "unix:///x"}})
	app := NewApp(cfg, mgr.Hosts()[0], mgr.clients["only"])
	app.hostManager = mgr

	next, _ := app.Update(qaSwitchKey('h'))
	app = next.(App)
	require.True(t, app.hostPicker.open, "h must open host picker")

	// Cursor movement must stay clamped with a single entry.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyDown})
	app = next.(App)
	assert.Equal(t, 0, app.hostPicker.cursor, "cursor must not move past single host")

	// Enter on the only host is a valid re-select of the current host.
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.False(t, app.hostPicker.open)
	require.NotNil(t, cmd)
	assert.True(t, app.hostSwitching, "switching state must be set")
	assert.EqualValues(t, 1, app.hostGen, "switch must bump host generation")

	msg := cmd()
	result, ok := msg.(hostSwitchResultMsg)
	require.True(t, ok, "command must yield hostSwitchResultMsg, got %T", msg)
	assert.EqualValues(t, 1, result.hostGen)
	assert.NoError(t, result.err)

	next, cmd2 := app.Update(result)
	app = next.(App)
	assert.False(t, app.hostSwitching)
	assert.Equal(t, viewContainers, app.view)
	assert.Equal(t, "only", app.host.Name)
	assert.NotNil(t, cmd2, "successful switch must start events+fetch commands")

	// Esc closes the picker without switching.
	next, _ = app.Update(qaSwitchKey('h'))
	app = next.(App)
	require.True(t, app.hostPicker.open)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.False(t, app.hostPicker.open)
	assert.False(t, app.hostSwitching)
	assert.EqualValues(t, 1, app.hostGen, "Esc must not bump host generation")
}

func TestQAPhase3HostPickerKeyIsolation(t *testing.T) {
	app, _ := newQaAppWithManager(t, map[string]dockerx.Client{
		"local": &fakeClient{endpoint: "unix:///var/run/docker.sock"},
		"prod":  &fakeClient{endpoint: "tcp://10.0.0.5:2376"},
	})
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30

	next, _ := app.Update(qaSwitchKey('h'))
	app = next.(App)
	require.True(t, app.hostPicker.open)

	// List shortcuts are captured by the picker while open: 'd' must not open
	// the remove-confirm dialog and 'E' must not toggle the event stream.
	next, _ = app.Update(qaSwitchKey('d'))
	app = next.(App)
	assert.False(t, app.confirm.open, "d must not open confirm dialog while picker owns keys")

	next, _ = app.Update(qaSwitchKey('E'))
	app = next.(App)
	assert.False(t, app.eventsStarted, "E must not start events while picker owns keys")

	// Picker renders something meaningful.
	require.True(t, strings.Contains(app.View(), "prod") || app.View() != "")
	assert.True(t, app.View() != "")
}

func TestQAPhase3StaleHostSwitchResultDropped(t *testing.T) {
	app, _ := newQaAppWithManager(t, map[string]dockerx.Client{
		"local": &fakeClient{endpoint: "unix:///var/run/docker.sock"},
		"prod":  &fakeClient{endpoint: "tcp://10.0.0.5:2376"},
	})
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30

	// Begin switch to prod (hostGen -> 1), then simulate a second switch
	// (hostGen -> 2) before the first result arrives.
	next, cmd1 := app.Update(qaSwitchKey('h'))
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.EqualValues(t, 1, app.hostGen)

	next, _ = app.Update(qaSwitchKey('h'))
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyDown})
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.EqualValues(t, 2, app.hostGen)
	require.True(t, app.hostSwitching)

	// Deliver the FIRST (now stale) result: it must be dropped and not touch
	// host, view, or switching state.
	next, cmd := app.Update(hostSwitchResultMsg{
		hostGen: 1,
		host:    config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"},
		client:  &fakeClient{endpoint: "unix:///var/run/docker.sock"},
	})
	app = next.(App)
	assert.True(t, app.hostSwitching, "stale result must not clear hostSwitching")
	assert.EqualValues(t, 2, app.hostGen)
	assert.Equal(t, "local", app.host.Name, "stale result must not change host")
	assert.Nil(t, cmd, "stale result must not schedule commands")

	// Deliver the current (second) result: the switch completes.
	next, cmd = app.Update(hostSwitchResultMsg{
		hostGen: 2,
		host:    config.HostConfig{Name: "prod", URL: "tcp://10.0.0.5:2376"},
		client:  &fakeClient{endpoint: "tcp://10.0.0.5:2376"},
	})
	app = next.(App)
	assert.False(t, app.hostSwitching)
	assert.Equal(t, "prod", app.host.Name)
	assert.Equal(t, viewContainers, app.view)
	require.NotNil(t, cmd)
	_ = cmd1 // first switch's command; superseded, result already dropped
}

func TestQAPhase3LegacyZeroHostGenResultAccepted(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"},
		&fakeClient{endpoint: "unix:///var/run/docker.sock"})

	// Legacy commands tag nothing (hostGen 0); they must still be accepted.
	next, cmd := app.Update(hostSwitchResultMsg{
		hostGen: 0,
		host:    config.HostConfig{Name: "local"},
		client:  &fakeClient{endpoint: "unix:///var/run/docker.sock"},
	})
	app = next.(App)
	assert.False(t, app.hostSwitching)
	assert.Equal(t, viewContainers, app.view)
	require.NotNil(t, cmd)
}

func TestQAPhase3FailedSwitchRestoresSnapshot(t *testing.T) {
	app, _ := newQaAppWithManager(t, map[string]dockerx.Client{
		"local": &fakeClient{endpoint: "unix:///var/run/docker.sock"},
		// prod host missing from client map => Switch returns error
	})
	app.view = viewContainers
	app.containers = sampleContainers()
	app.loaded[resContainers] = true
	app.cursors[resContainers] = 1
	app.filter = "api"
	app.filterActive = true
	app.width, app.height = 100, 30

	before := app.snapshotHostState()

	next, _ := app.Update(qaSwitchKey('h'))
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyDown})
	app = next.(App)
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	msg := cmd()
	result, ok := msg.(hostSwitchResultMsg)
	require.True(t, ok)
	require.Error(t, result.err, "switch to prod must fail without a client")

	next, toastCmd := app.Update(result)
	app = next.(App)
	assert.False(t, app.hostSwitching)
	assert.Equal(t, "local", app.host.Name, "failed switch must retain old host")
	assert.Equal(t, viewContainers, app.view, "failed switch must restore prior view")
	assert.Equal(t, before.containers, app.containers, "list data must be restored")
	assert.Equal(t, 1, app.cursors[resContainers], "cursor must be restored")
	assert.Equal(t, "api", app.filter, "filter must be restored")
	assert.True(t, app.toast.visible, "failure must toast")
	assert.NotNil(t, toastCmd)
}

func TestQAPhase3HostEventStaleHostGenDropped(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local"}, &fakeClient{endpoint: "unix:///x"})
	app.view = viewContainers
	app.resource = resContainers
	app.loaded[resContainers] = true
	app.hostGen = 5
	app.eventGen = 1

	// Late event from a superseded host: dropped, no toast, no refresh.
	next, cmd := app.Update(eventStreamMsg{
		hostGen:  4,
		eventGen: 1,
		event:    stream.Event{Event: dockerx.DockerEvent{Type: "container", Action: "die", ActorID: "dead"}},
	})
	app = next.(App)
	assert.Nil(t, cmd, "stale hostGen event must not schedule anything")
	assert.False(t, app.toast.visible)
	assert.True(t, app.loaded[resContainers])

	// Legacy zero hostGen events are still accepted.
	next, cmd = app.Update(eventStreamMsg{
		hostGen:  0,
		eventGen: 1,
		event:    stream.Event{Event: dockerx.DockerEvent{Type: "container", Action: "die", ActorID: "dead"}},
	})
	app = next.(App)
	require.NotNil(t, cmd, "legacy zero hostGen event must be handled")
	assert.True(t, next.(App).toast.visible)
}

func TestQAPhase3HostEventWrongTabToastsButDoesNotStealRefresh(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local"}, &fakeClient{endpoint: "unix:///x"})
	app.view = viewContainers
	app.resource = resImages // user is on the images tab
	app.loaded[resImages] = true
	app.loaded[resContainers] = true
	app.images = sampleImages()
	app.refreshing = false

	// A container event arrives while the images tab is active: toast yes,
	// but no cross-tab containers fetch.
	next, cmd := app.Update(eventStreamMsg{
		hostGen:  0,
		eventGen: 0,
		event:    stream.Event{Event: dockerx.DockerEvent{Type: "container", Action: "start", ActorID: "c1"}},
	})
	app = next.(App)
	require.NotNil(t, cmd, "event must produce a toast command")
	assert.True(t, app.toast.visible)

	msgs := collectBatchMsgs(cmd)
	for _, m := range msgs {
		if _, ok := m.(containersMsg); ok {
			t.Errorf("event for non-active tab must not schedule a containers fetch: %T", m)
		}
	}
}

func TestQAPhase3HostEventRightTabSchedulesRefreshOnce(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local"}, &fakeClient{endpoint: "unix:///x"})
	app.view = viewContainers
	app.resource = resContainers
	app.loaded[resContainers] = true
	app.refreshing = false

	next, cmd := app.Update(eventStreamMsg{
		event: stream.Event{Event: dockerx.DockerEvent{Type: "container", Action: "die", ActorID: "c1"}},
	})
	app = next.(App)
	require.NotNil(t, cmd)
	assert.True(t, next.(App).refreshing, "in-flight refresh flag must be set")
	assert.True(t, next.(App).toast.visible)
}

func TestQAPhase3EventToggleTwiceAndReconnect(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	var eventsStarted atomic.Int32
	cli := &fakeClient{endpoint: "unix:///x"}
	cli.eventsFn = func(ctx context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		eventsStarted.Add(1)
		events := make(chan dockerx.DockerEvent)
		errs := make(chan error)
		go func() {
			<-ctx.Done()
			close(events)
			close(errs)
		}()
		return events, errs, nil
	}
	app := NewApp(cfg, config.HostConfig{Name: "local"}, cli)

	// E starts the stream.
	next, cmd := app.Update(qaSwitchKey('E'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.True(t, app.eventsStarted)
	assert.NotNil(t, app.eventCancel)

	// E again stops it.
	next, _ = app.Update(qaSwitchKey('E'))
	app = next.(App)
	assert.False(t, app.eventsStarted)
	assert.Nil(t, app.eventCancel)
	assert.Nil(t, app.eventCh)

	// E a third time reconnects with a fresh stream.
	next, cmd = app.Update(qaSwitchKey('E'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.True(t, app.eventsStarted)
	assert.GreaterOrEqual(t, app.eventGen, uint64(1), "stop/start must bump eventGen")
	if app.eventCancel != nil {
		app.eventCancel()
	}
	require.Eventually(t, func() bool { return eventsStarted.Load() >= 2 }, time.Second, 10*time.Millisecond)
}

func TestQAPhase3EventErrorStopsStreamWithoutReconnectLoop(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local"}, &fakeClient{endpoint: "unix:///x"})
	app.view = viewContainers
	app.eventsStarted = true
	app.eventGen = 1

	// An in-stream error must stop the stream exactly once and toast; it must
	// NOT immediately restart (no tight reconnect loop).
	next, cmd := app.Update(eventStreamMsg{
		hostGen:  0,
		eventGen: 1,
		event:    stream.Event{Err: errDial("boom")},
	})
	app = next.(App)
	assert.False(t, app.eventsStarted)
	assert.NotNil(t, app.eventErr)
	require.NotNil(t, cmd)
	assert.True(t, app.toast.visible)
	msgs := collectBatchMsgs(cmd)
	for _, m := range msgs {
		if _, ok := m.(eventStreamMsg); ok {
			t.Errorf("error handling must not reschedule an event stream command")
		}
	}

	// EOF behaves the same way, minus the error. Note stopEventStream already
	// bumped eventGen, so a late EOF from the old stream (eventGen 1) must be
	// dropped entirely, while a fresh EOF (eventGen 2) clears eventErr.
	next, cmdEOF := app.Update(eventStreamMsg{
		hostGen:  0,
		eventGen: 1,
		event:    stream.Event{EOF: true},
	})
	app = next.(App)
	assert.Nil(t, cmdEOF, "EOF from a stopped stream generation must be dropped")
	assert.NotNil(t, app.eventErr, "dropped EOF must not clear the surfaced error")

	next, _ = app.Update(eventStreamMsg{
		hostGen:  0,
		eventGen: 2,
		event:    stream.Event{EOF: true},
	})
	app = next.(App)
	assert.False(t, app.eventsStarted)
	assert.Nil(t, app.eventErr)
}

func TestQAPhase3SwitchCancelsDetailStreams(t *testing.T) {
	app, _ := newQaAppWithManager(t, map[string]dockerx.Client{
		"local": &fakeClient{endpoint: "unix:///var/run/docker.sock"},
		"prod":  &fakeClient{endpoint: "tcp://10.0.0.5:2376"},
	})
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30
	fc := app.client.(*fakeClient)

	// Open the logs detail view (starts a blocking log stream reader).
	next, _ := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	app = next.(App)
	require.Equal(t, viewDetail, app.view)
	logReader := waitForReader(t, func() *blockingReadCloser { return fc.lastLog() })

	// Start a host switch while the detail stream is live: the reader must be
	// closed immediately.
	next, _ = app.Update(qaSwitchKey('h'))
	app = next.(App)
	require.True(t, app.hostPicker.open)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.True(t, app.hostSwitching)
	waitClosed(t, logReader, "host switch must cancel an active log stream")
	assert.Equal(t, viewLoading, app.view)
}

func TestQAPhase3SwitchClearsStateWhileLoading(t *testing.T) {
	app, _ := newQaAppWithManager(t, map[string]dockerx.Client{
		"local": &fakeClient{endpoint: "unix:///var/run/docker.sock"},
		"prod":  &fakeClient{endpoint: "tcp://10.0.0.5:2376"},
	})
	app.view = viewContainers
	app.containers = sampleContainers()
	app.images = sampleImages()
	app.networks = sampleNetworks()
	app.volumes = sampleVolumes()
	app.loaded = [resCount]bool{true, true, true, true}
	app.filter = "foo"
	app.filterActive = true
	app.resource = resVolumes

	next, _ := app.Update(qaSwitchKey('h'))
	app = next.(App)
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	assert.Equal(t, viewLoading, app.view)
	assert.Nil(t, app.containers)
	assert.Nil(t, app.images)
	assert.Nil(t, app.networks)
	assert.Nil(t, app.volumes)
	assert.False(t, app.loaded[0] || app.loaded[1] || app.loaded[2] || app.loaded[3])
	assert.Empty(t, app.filter)
	assert.False(t, app.filterActive)
	assert.Equal(t, resContainers, app.resource)
}

func TestQAPhase3NewAppLegacyStillWorks(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	host := config.HostConfig{Name: "solo", URL: "unix:///x"}
	app := NewApp(cfg, host, &fakeClient{endpoint: "unix:///x"})
	assert.Nil(t, app.hostManager, "legacy NewApp must not attach a manager")

	// Host picker falls back to the single current host.
	next, _ := app.Update(qaSwitchKey('h'))
	app = next.(App)
	require.True(t, app.hostPicker.open)
	assert.Equal(t, 0, app.hostPicker.cursor)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	// No manager => toast only, no switch.
	assert.False(t, app.hostPicker.open)
	assert.False(t, app.hostSwitching)
	assert.True(t, next.(App).toast.visible)
	assert.Contains(t, next.(App).toast.message, "单 host")
	if cmd != nil {
		msg := cmd()
		if _, ok := msg.(hostSwitchResultMsg); ok {
			t.Errorf("single-host mode must not emit hostSwitchResultMsg, got %T", msg)
		}
	}
}
