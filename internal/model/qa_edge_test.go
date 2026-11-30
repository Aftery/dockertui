package model

import (
	"strings"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newErrorApp(t *testing.T) App {
	t.Helper()
	cfg := config.Default()
	cfg.AutoStartDocker = false
	m := NewApp(cfg, config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}, &fakeClient{endpoint: "unix:///var/run/docker.sock"})
	next, _ := m.Update(probeResultMsg{err: errDial("connection refused")})
	app := next.(App)
	require.Equal(t, viewError, app.view)
	return app
}

type errDial string

func (e errDial) Error() string { return string(e) }

func TestAppViewErrorRetryRReturnsToLoadingAndProbes(t *testing.T) {
	app := newErrorApp(t)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	require.NotNil(t, cmd)
	app2 := next.(App)
	assert.Equal(t, viewLoading, app2.view)
	assert.Nil(t, app2.startErr)

	// Other keys do not trigger a retry.
	_, cmdQ := newErrorApp(t).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	assert.Nil(t, cmdQ)
}

func TestAppViewErrorStartDaemonGating(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false

	// Remote tcp host: 's' must be a no-op even with systemd present.
	mRemote := NewApp(cfg, config.HostConfig{Name: "prod", URL: "tcp://10.0.0.5:2376"}, &fakeClient{endpoint: "tcp://10.0.0.5:2376"})
	mRemote.hasSystemd = func() bool { return true }
	next, _ := mRemote.Update(probeResultMsg{err: errDial("refused")})
	appRemote := next.(App)
	require.Equal(t, viewError, appRemote.view)
	_, cmd := appRemote.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	assert.Nil(t, cmd, "s must not start dockerd for remote hosts")
	assert.False(t, appRemote.autoStartTried)

	// Local unix host without systemd: also a no-op.
	mLocal := NewApp(cfg, config.HostConfig{Name: "l", URL: "unix:///var/run/docker.sock"}, &fakeClient{endpoint: "unix:///var/run/docker.sock"})
	mLocal.hasSystemd = func() bool { return false }
	next, _ = mLocal.Update(probeResultMsg{err: errDial("refused")})
	appLocal := next.(App)
	_, cmd = appLocal.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	assert.Nil(t, cmd, "s must not start dockerd without systemd")
}

func TestAppTickRefreshScheduling(t *testing.T) {
	cfg := config.Default()
	cfg.AutoStartDocker = false
	app := NewApp(cfg, config.HostConfig{Name: "local"}, &fakeClient{endpoint: "unix:///var/run/docker.sock"})

	// While loading: tick does not fetch containers and does not reschedule.
	_, cmd := app.Update(tickMsg{})
	require.Nil(t, cmd)

	// On containers view: tick reschedules and fetches.
	app.view = viewContainers
	app.containers = sampleContainers()
	_, cmd = app.Update(tickMsg{})
	require.NotNil(t, cmd)
	msgs := collectBatchMsgs(cmd)
	var hasTick bool
	for _, m := range msgs {
		if _, ok := m.(tickMsg); ok {
			hasTick = true
		}
	}
	assert.True(t, hasTick, "tick must reschedule itself on containers view")

	// While a fetch is already in flight, tick only reschedules.
	app.refreshing = true
	var nextM tea.Model
	nextM, cmd = app.Update(tickMsg{})
	msgs = collectBatchMsgs(cmd)
	require.Len(t, msgs, 1)
	assert.True(t, nextM.(App).refreshing, "tick must not clear refreshing")
}

func TestAppToastExpiryStaleVsCurrentID(t *testing.T) {
	app := newErrorApp(t)
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30

	next, _ := app.Update(containerActionResultMsg{action: "start", containerID: "111111111111abcdef", containerName: "api-server"})
	app = next.(App)
	require.True(t, app.toast.visible)
	current := app.toast.id

	// Stale (older) toastExpireMsg must not hide the current toast.
	next, _ = app.Update(toastExpireMsg{id: current - 1})
	assert.True(t, next.(App).toast.visible)

	// Current id hides it.
	next, _ = next.Update(toastExpireMsg{id: current})
	assert.False(t, next.(App).toast.visible)

	// A future (unknown) id must not hide the current toast either.
	next, _ = app.Update(containerActionResultMsg{action: "start", containerID: "111111111111abcdef", containerName: "api-server"})
	app = next.(App)
	next, _ = app.Update(toastExpireMsg{id: app.toast.id + 1})
	assert.True(t, next.(App).toast.visible)
}

func TestAppHelpAndConfirmOverlayKeyIsolation(t *testing.T) {
	app := newErrorApp(t)
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30

	// Confirm dialog captures all keys: quit shortcut must not fire, dialog stays open.
	next, _ := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}}) // opens remove confirm
	appC := next.(App)
	require.True(t, appC.confirm.open)

	fc := appC.client.(*fakeClient)
	next, _ = appC.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	assert.True(t, next.(App).confirm.open, "q must not quit or close confirm dialog")
	assert.False(t, fc.removed()) // no remove executed

	// Help overlay captures keys while open.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	appH := next.(App)
	require.True(t, appH.help.open)
	next, _ = appH.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	assert.False(t, next.(App).help.open, "q must close help, not quit the app")
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEsc})
	assert.False(t, next.(App).help.open)
}

func (f *fakeClient) removed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.removedIDs) > 0
}

func TestAppDetailTabSwitchCancelsStreamsNoLeak(t *testing.T) {
	app := newErrorApp(t)
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 100, 30
	fc := app.client.(*fakeClient)

	// Open logs detail tab.
	next, _ := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	app = next.(App)
	require.Equal(t, viewDetail, app.view)
	logReader := waitForReader(t, func() *blockingReadCloser { return fc.lastLog() })

	// Switch to stats detail ('t'): the log stream reader must be closed so no
	// goroutine leaks.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	app = next.(App)
	require.Equal(t, viewDetail, app.view)
	require.Equal(t, detailTabStats, app.detail.tab)
	statsReader := waitForReader(t, func() *blockingReadCloser { return fc.lastStats() })
	waitClosed(t, logReader, "switching tabs must close the previous log stream reader")

	// Cycle to next tab ('tab' from stats goes to env): stats stream must be
	// closed as well.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	require.Equal(t, detailTabEnv, app.detail.tab)
	waitClosed(t, statsReader, "switching to env tab must close the stats stream reader")
}

func waitClosed(t *testing.T, r *blockingReadCloser, msg string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-r.closedCh:
			return
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Fatal(msg)
}

func TestAppBodyAreaHeightFloorAndTinyView(t *testing.T) {
	app := newErrorApp(t)
	app.view = viewContainers
	app.containers = sampleContainers()
	app.width, app.height = 40, 10

	assert.GreaterOrEqual(t, app.bodyAreaHeight(), 5, "bodyAreaHeight must never go below 5")
	assert.GreaterOrEqual(t, app.tableBodyHeight(), 5)

	// Toast reduces body height but floor still applies.
	next, _ := app.Update(containerActionResultMsg{action: "start", containerID: "111111111111abcdef", containerName: "api-server"})
	appT := next.(App)
	assert.True(t, appT.toast.visible)
	assert.GreaterOrEqual(t, appT.bodyAreaHeight(), 5)

	// View must not panic and must produce non-empty output at tiny sizes.
	out := appT.View()
	assert.NotEmpty(t, out)

	// Even smaller: 40x4 — body height floor keeps render safe.
	appT.height = 4
	assert.GreaterOrEqual(t, appT.bodyAreaHeight(), 5)
	assert.NotPanics(t, func() { _ = appT.View() })

	// Zero size (before any WindowSizeMsg) must not panic either.
	appT.width, appT.height = 0, 0
	assert.NotPanics(t, func() { _ = appT.View() })
	out = appT.View()
	assert.True(t, strings.Contains(out, "名称") || out != "", "view renders something")
}
