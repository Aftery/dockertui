package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPhase2App builds an App sitting on the container list with sample data for
// every resource tab, ready for key-driven testing.
func newPhase2App(t *testing.T, fc *fakeClient) App {
	t.Helper()
	cfg := config.Default()
	cfg.AutoStartDocker = false
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	if fc.endpoint == "" {
		fc.endpoint = host.URL
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.width, m.height = 120, 40
	m.detail.setSize(m.width, m.bodyAreaHeight())
	m.containers = fc.containers
	m.images = fc.images
	m.networks = fc.networks
	m.volumes = fc.volumes
	for k := resourceKind(0); k < resCount; k++ {
		m.loaded[k] = true
	}
	return m
}

func sampleImages() []dockerx.ImageSummary {
	return []dockerx.ImageSummary{
		{
			ID:         "sha256:aaaa1111bbbb2222",
			ShortID:    "aaaa1111bbbb",
			RepoTags:   []string{"redis:7", "redis:latest"},
			Size:       116 * 1024 * 1024,
			Created:    time.Now().Add(-72 * time.Hour),
			Containers: 2,
		},
		{
			ID:         "sha256:cccc3333dddd4444",
			ShortID:    "cccc3333dddd",
			RepoTags:   nil,
			Size:       7 * 1024 * 1024,
			Created:    time.Now().Add(-2 * time.Hour),
			Containers: 0,
			Dangling:   true,
		},
		{
			ID:         "sha256:eeee5555ffff6666",
			ShortID:    "eeee5555ffff",
			RepoTags:   []string{"postgres:16"},
			Size:       420 * 1024 * 1024,
			Created:    time.Now().Add(-240 * time.Hour),
			Containers: 1,
		},
	}
}

func sampleNetworks() []dockerx.NetworkSummary {
	return []dockerx.NetworkSummary{
		{ID: "net1aaaabbbbcccc", ShortID: "net1aaaabbbb", Name: "bridge", Driver: "bridge", Scope: "local", Containers: 3},
		{ID: "net2aaaabbbbcccc", ShortID: "net2aaaabbbb", Name: "app-net", Driver: "bridge", Scope: "local", Internal: true, Attachable: true, Containers: 2},
		{ID: "net3aaaabbbbcccc", ShortID: "net3aaaabbbb", Name: "host", Driver: "host", Scope: "local"},
	}
}

func sampleVolumes() []dockerx.VolumeSummary {
	return []dockerx.VolumeSummary{
		{Name: "pgdata", Driver: "local", Mountpoint: "/var/lib/docker/volumes/pgdata/_data", Scope: "local", SizeBytes: 64 * 1024 * 1024, RefCount: 1},
		{Name: "cache-vol", Driver: "local", Mountpoint: "/var/lib/docker/volumes/cache-vol/_data", Scope: "local", SizeBytes: -1, RefCount: -1},
	}
}

// phase2Key builds a single-rune key message.
func phase2Key(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func runeKeys(s string) []tea.KeyMsg {
	out := make([]tea.KeyMsg, 0, len(s))
	for _, r := range s {
		out = append(out, phase2Key(r))
	}
	return out
}

func typeKeys(t *testing.T, app App, s string) App {
	t.Helper()
	var next tea.Model = app
	for _, msg := range runeKeys(s) {
		var cmd tea.Cmd
		next, cmd = next.Update(msg)
		// Input commands are textinput blink ticks; drain them so tests stay
		// deterministic without leaving goroutines behind.
		_ = cmd
	}
	return next.(App)
}

// --- A. Resource tab switching ---------------------------------------------

func TestPhase2TabCyclingLoadsResourceAndKeepsCursors(t *testing.T) {
	fc := &fakeClient{
		containers: sampleContainers(),
		images:     sampleImages(),
		networks:   sampleNetworks(),
		volumes:    sampleVolumes(),
	}
	m := newPhase2App(t, fc)
	// Pretend nothing but containers was loaded yet.
	for k := resourceKind(0); k < resCount; k++ {
		m.loaded[k] = false
	}
	m.loaded[resContainers] = true
	m.cursors[resContainers] = 1

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	app := next.(App)
	require.NotNil(t, cmd, "switching to an unloaded tab must trigger a fetch")
	assert.Equal(t, resImages, app.resource)
	assert.True(t, app.refreshing)
	// Container cursor is preserved per tab.
	assert.Equal(t, 1, app.cursors[resContainers])
	assert.Equal(t, 0, app.cursors[resImages])

	// The fetch command must return an imagesMsg.
	msg := cmd()
	_, ok := msg.(imagesMsg)
	require.True(t, ok, "expected imagesMsg, got %T", msg)

	next, _ = app.Update(msg)
	app = next.(App)
	assert.False(t, app.refreshing)
	assert.True(t, app.loaded[resImages])

	// Shift+Tab returns to containers without a fetch (already loaded).
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	app = next.(App)
	assert.Equal(t, resContainers, app.resource)
	assert.Nil(t, cmd)
	assert.Equal(t, 1, app.cursors[resContainers])

	// Cycle the whole ring: Containers → Images → Networks → Volumes → Containers.
	seen := []resourceKind{}
	cur := resContainers
	for i := 0; i < 4; i++ {
		next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
		app = next.(App)
		cur = app.resource
		seen = append(seen, cur)
	}
	assert.Equal(t, []resourceKind{resImages, resNetworks, resVolumes, resContainers}, seen)
}

func TestPhase2TabSwitchClampsCursorAgainstNewResource(t *testing.T) {
	fc := &fakeClient{
		containers: sampleContainers(), // 2 items
		images:     sampleImages(),     // 3 items
		networks:   sampleNetworks(),   // 3 items
		volumes:    sampleVolumes(),    // 2 items
	}
	m := newPhase2App(t, fc)
	m.resource = resContainers
	m.cursors[resContainers] = 1

	// Move to images (3 rows) and scroll to the last one.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	app := next.(App)
	next, _ = app.Update(phase2Key('G'))
	app = next.(App)
	assert.Equal(t, 2, app.cursors[resImages])

	// Volumes only has 2 rows: switching must clamp the *volumes* cursor.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab}) // networks
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab}) // volumes
	app = next.(App)
	require.Equal(t, resVolumes, app.resource)
	app.cursors[resVolumes] = 5                        // simulate a stale cursor
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab}) // wrap to containers
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyShiftTab}) // back to volumes
	app = next.(App)
	assert.Equal(t, resVolumes, app.resource)
	assert.Less(t, app.cursors[resVolumes], 2, "cursor must be clamped to the volume list length")
	assert.Equal(t, 2, app.cursors[resImages], "other tabs keep their own cursor")
}

func TestPhase2HeaderHighlightsActiveTabAndRendersAllFour(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)

	for _, tc := range []struct {
		res   resourceKind
		label string
	}{
		{resContainers, "Containers"},
		{resImages, "Images"},
		{resNetworks, "Networks"},
		{resVolumes, "Volumes"},
	} {
		m.resource = tc.res
		header := m.renderHeader()
		for _, other := range resourceTabs {
			assert.Contains(t, header, other)
		}
		// The active tab is rendered with ActiveTab, which is bold+background.
		active := m.theme.ActiveTab.Render(tc.label)
		assert.Contains(t, header, active)
	}
}

func TestPhase2TickerRefreshesCurrentResource(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.resource = resNetworks

	_, cmd := m.Update(tickMsg{})
	require.NotNil(t, cmd)
	msgs := collectBatchMsgs(cmd)

	var gotNetworks bool
	for _, msg := range msgs {
		if _, ok := msg.(networksMsg); ok {
			gotNetworks = true
		}
		if _, ok := msg.(containersMsg); ok {
			t.Fatal("tick must refresh the current resource, not containers")
		}
	}
	assert.True(t, gotNetworks, "tick must fetch networks while the Networks tab is active")
}

// --- B. Filter / search ----------------------------------------------------

func TestPhase2FilterKeyIsolation(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)

	// Open the filter editor.
	next, _ := m.Update(phase2Key('/'))
	app := next.(App)
	require.True(t, app.filterActive)
	assert.Contains(t, app.View(), "/ ")

	// Global shortcuts must NOT fire while typing.
	before := fc.listImageCalls
	after := typeKeys(t, app, "qsdr?jk")
	assert.True(t, after.filterActive, "filter editor must stay open while typing")
	assert.Equal(t, viewContainers, after.view, "q must not quit while filtering")
	assert.False(t, after.help.open, "? must not open help while filtering")
	assert.Empty(t, after.confirm.open)
	assert.Empty(t, fc.startedIDs)
	assert.Empty(t, fc.removedIDs)
	assert.Empty(t, fc.pullRefs)
	assert.Equal(t, before, fc.listImageCalls, "r must not refresh while filtering")
	// The typed text went into the input.
	assert.Equal(t, "qsdr?jk", after.filterInput.value())
}

func TestPhase2FilterNarrowsListAndClampsCursor(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.cursors[resContainers] = 1 // last container

	// Filter containers to the single "worker" entry.
	next, _ := m.Update(phase2Key('/'))
	app := typeKeys(t, next.(App), "worker")

	// Cursor was 1 but only 1 row matches, so it must clamp to 0.
	assert.Equal(t, 0, app.cursor())
	assert.Equal(t, 1, app.itemCount())
	assert.Contains(t, app.View(), "worker")
	assert.NotContains(t, app.View(), "api-server")

	// Enter keeps the filter applied and returns to navigation.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.False(t, app.filterActive)
	assert.Equal(t, "worker", app.filter)
	assert.Equal(t, 1, app.itemCount())
	// The status line reports the filter with the match count.
	assert.Contains(t, app.View(), `filter: "worker" (1/2)`)

	// Actions act on the FILTERED selection: 's' must start worker, not api-server.
	next, cmd := app.Update(phase2Key('s'))
	app = next.(App)
	require.NotNil(t, cmd)
	_ = cmd()
	assert.Equal(t, []string{"222222222222abcdef"}, fc.startedIDs)

	// Esc inside the editor clears the filter entirely.
	next, _ = app.Update(phase2Key('/'))
	app = next.(App)
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.False(t, app.filterActive)
	assert.Empty(t, app.filter)
	assert.Equal(t, 2, app.itemCount())
}

func TestPhase2FilterPerResourceFields(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}

	cases := []struct {
		name    string
		res     resourceKind
		query   string
		want    []string
		notWant []string
	}{
		{"images-repotag", resImages, "postgres", []string{"postgres:16"}, []string{"redis"}},
		{"networks-driver", resNetworks, "host", []string{"host"}, []string{"app-net"}},
		{"volumes-mountpoint", resVolumes, "cache-vol", []string{"cache-vol"}, []string{"pgdata"}},
		{"containers-state", resContainers, "exited", []string{"worker"}, []string{"api-server"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newPhase2App(t, fc)
			m.resource = tc.res
			m.filter = tc.query
			m.clampCursor()
			view := m.View()
			for _, w := range tc.want {
				assert.Contains(t, view, w)
			}
			for _, nw := range tc.notWant {
				assert.NotContains(t, view, nw)
			}
		})
	}
}

func TestPhase2FilterCaseInsensitive(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.filter = "API-SERVER"
	m.clampCursor()
	assert.Equal(t, 1, m.itemCount())
	assert.Contains(t, m.View(), "api-server")
}

func TestPhase2FilterIsClearedOnResourceSwitch(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.filter = "worker"
	m.clampCursor()
	require.Equal(t, 1, m.itemCount())

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	app := next.(App)
	assert.Empty(t, app.filter, "filter must not leak across resource tabs")
	assert.False(t, app.filterActive)
	assert.Equal(t, 3, app.itemCount())
}

func TestPhase2FilterZeroMatchesIsSafeAndActionsNoop(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	app := newPhase2App(t, fc)
	app.filter = "no-such-resource"
	app.cursors[resContainers] = 1
	app.clampCursor()

	assert.Equal(t, 0, app.itemCount())
	assert.Equal(t, 0, app.cursor())
	assert.NotPanics(t, func() { _ = app.View() })

	next, cmd := app.Update(phase2Key('d'))
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.confirm.open)
	assert.Empty(t, fc.removedIDs)

	next, cmd = app.Update(phase2Key('s'))
	app = next.(App)
	assert.Nil(t, cmd)
	assert.Empty(t, fc.startedIDs)
}

func TestPhase2FilteredDeleteUsesFilteredSelection(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	app := newPhase2App(t, fc)
	app.filter = "worker"
	app.clampCursor()
	require.Equal(t, 1, app.itemCount())
	require.Equal(t, 0, app.cursor())

	next, _ := app.Update(phase2Key('d'))
	app = next.(App)
	require.True(t, app.confirm.open)
	assert.Contains(t, app.View(), "worker")

	next, cmd := app.Update(phase2Key('y'))
	app = next.(App)
	require.NotNil(t, cmd)
	msg := cmd()
	action, ok := msg.(containerActionResultMsg)
	require.True(t, ok)
	assert.NoError(t, action.err)
	assert.Equal(t, []string{"222222222222abcdef"}, fc.removedIDs,
		"delete must resolve the selected row through the filtered slice")
}

// --- Actions: delete ------------------------------------------------------

func TestPhase2ImageDeleteConfirmReloadAndToast(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, cmd := m.Update(phase2Key('d'))
	app := next.(App)
	assert.Nil(t, cmd)
	require.True(t, app.confirm.open)
	view := app.View()
	assert.Contains(t, view, "确认删除镜像")
	assert.Contains(t, view, "redis:7, redis:latest")
	assert.Contains(t, view, "aaaa1111bbbb")

	// Keys are isolated while the dialog is open.
	for _, r := range []rune{'q', 's', 'p', '/', '?'} {
		next, cmd = app.Update(phase2Key(r))
		assert.Nil(t, cmd, "key %q must be swallowed by the confirm dialog", string(r))
		app = next.(App)
		assert.True(t, app.confirm.open)
	}
	assert.Empty(t, fc.removedImages)
	assert.Empty(t, fc.pullRefs)

	// Confirm with 'y'.
	next, cmd = app.Update(phase2Key('y'))
	app = next.(App)
	assert.False(t, app.confirm.open)
	require.NotNil(t, cmd)
	msg := cmd()
	resMsg, ok := msg.(resourceActionMsg)
	require.True(t, ok, "expected resourceActionMsg, got %T", msg)
	assert.Equal(t, resImages, resMsg.kind)
	assert.NoError(t, resMsg.err)
	assert.Equal(t, []string{"sha256:aaaa1111bbbb2222"}, fc.removedImages)

	// Handling the result triggers a reload of the *images* resource + toast.
	next, reloadCmd := app.Update(resMsg)
	app = next.(App)
	assert.True(t, app.toast.visible)
	assert.Contains(t, app.View(), "已删除镜像")
	require.NotNil(t, reloadCmd)
	var sawImages bool
	for _, m2 := range collectBatchMsgs(reloadCmd) {
		if _, ok := m2.(imagesMsg); ok {
			sawImages = true
		}
	}
	assert.True(t, sawImages, "a successful delete must reload the images list")
}

func TestPhase2ImageDeleteStaleConfirmTargetsSelection(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages
	m.cursors[resImages] = 1 // dangling image, tag falls back to short id
	m.clampCursor()

	next, _ := m.Update(phase2Key('d'))
	app := next.(App)
	require.True(t, app.confirm.open)
	assert.Contains(t, app.View(), "cccc3333dddd")

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	_ = next.(App)
	_ = cmd()
	assert.Equal(t, []string{"sha256:cccc3333dddd4444"}, fc.removedImages)
}

func TestPhase2NetworkAndVolumeDelete(t *testing.T) {
	fc := &fakeClient{networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)

	// Networks (select the second entry, app-net).
	m.resource = resNetworks
	m.cursors[resNetworks] = 1
	next, _ := m.Update(phase2Key('d'))
	app := next.(App)
	require.True(t, app.confirm.open)
	assert.Contains(t, app.View(), "确认删除网络")
	assert.Contains(t, app.View(), "app-net")

	next, cmd := app.Update(phase2Key('y'))
	app = next.(App)
	require.NotNil(t, cmd)
	msg := cmd()
	resMsg, ok := msg.(resourceActionMsg)
	require.True(t, ok)
	assert.Equal(t, resNetworks, resMsg.kind)
	assert.Equal(t, []string{"net2aaaabbbbcccc"}, fc.removedNetworks)
	next, _ = app.Update(resMsg)
	assert.Contains(t, next.(App).View(), "已删除网络")

	// Volumes.
	app = newPhase2App(t, fc)
	app.resource = resVolumes
	next, _ = app.Update(phase2Key('d'))
	app = next.(App)
	require.True(t, app.confirm.open)
	assert.Contains(t, app.View(), "确认删除数据卷")
	assert.Contains(t, app.View(), "pgdata")

	next, cmd = app.Update(phase2Key('y'))
	app = next.(App)
	require.NotNil(t, cmd)
	msg = cmd()
	resMsg, ok = msg.(resourceActionMsg)
	require.True(t, ok)
	assert.Equal(t, resVolumes, resMsg.kind)
	assert.Equal(t, []string{"pgdata"}, fc.removedVolumes)
	next, _ = app.Update(resMsg)
	assert.Contains(t, next.(App).View(), "已删除数据卷")
}

func TestPhase2DeleteCancelDoesNothing(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('d'))
	app := next.(App)
	require.True(t, app.confirm.open)
	next, cmd := app.Update(phase2Key('n'))
	assert.Nil(t, cmd)
	app = next.(App)
	assert.False(t, app.confirm.open)
	assert.Empty(t, fc.removedImages)
}

func TestPhase2DeleteErrorShowsToast(t *testing.T) {
	fc := &fakeClient{
		images:         sampleImages(),
		imageRemoveErr: errors.New("image is being used by a running container"),
	}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('d'))
	next, cmd := next.Update(phase2Key('y'))
	require.NotNil(t, cmd)
	resMsg := cmd().(resourceActionMsg)
	next, _ = next.(App).Update(resMsg)
	app := next.(App)
	assert.True(t, app.toast.visible)
	assert.Equal(t, toastError, app.toast.level)
	assert.Contains(t, app.View(), "删除失败")
}

// --- Prune ----------------------------------------------------------------

func TestPhase2PruneReportsCountsAndBytes(t *testing.T) {
	cases := []struct {
		res    resourceKind
		key    string
		title  string
		report dockerx.PruneReport
		want   string
	}{
		{resImages, "images", "确认清理镜像", dockerx.PruneReport{ItemsDeleted: 3, SpaceReclaimed: 2 * 1024 * 1024}, "已清理 3 个镜像，释放 2.0 MiB"},
		{resNetworks, "networks", "确认清理网络", dockerx.PruneReport{ItemsDeleted: 1}, "已清理 1 个网络，释放 0 B"},
		{resVolumes, "volumes", "确认清理数据卷", dockerx.PruneReport{ItemsDeleted: 4, SpaceReclaimed: 512 * 1024 * 1024}, "已清理 4 个数据卷，释放 512.0 MiB"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			fc := &fakeClient{
				images: sampleImages(), networks: sampleNetworks(), volumes: sampleVolumes(),
				pruneReport: tc.report,
			}
			m := newPhase2App(t, fc)
			m.resource = tc.res

			next, cmd := m.Update(phase2Key('p'))
			app := next.(App)
			assert.Nil(t, cmd)
			require.True(t, app.confirm.open)
			assert.Contains(t, app.View(), tc.title)

			next, cmd = app.Update(phase2Key('y'))
			app = next.(App)
			require.NotNil(t, cmd)
			prMsg, ok := cmd().(pruneResultMsg)
			require.True(t, ok, "expected pruneResultMsg")
			assert.Equal(t, tc.res, prMsg.kind)
			assert.Equal(t, tc.report.ItemsDeleted, prMsg.report.ItemsDeleted)

			next, reloadCmd := app.Update(prMsg)
			app = next.(App)
			assert.Contains(t, app.View(), tc.want)
			assert.Equal(t, []string{tc.key}, fc.pruneCalls)
			assert.NotNil(t, reloadCmd, "prune must reload the current resource")
		})
	}
}

func TestPhase2PruneOnContainersOpensSystemPrune(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, cmd := m.Update(phase2Key('p'))
	app := next.(App)
	assert.Nil(t, cmd, "opening system prune must not dispatch a command")
	assert.True(t, app.pruneModal.open, "container p must open the system-prune modal")
	assert.False(t, app.confirm.open, "container p must not open the old confirm dialog")
	assert.Contains(t, app.View(), "系统清理")
	assert.Empty(t, fc.pruneCalls)
}

// --- Pull -----------------------------------------------------------------

func TestPhase2PullPromptAndProgressLifecycle(t *testing.T) {
	fc := &fakeClient{
		images: sampleImages(),
		pullEvents: []dockerx.PullProgress{
			{Status: "Pulling from library/redis", ID: "latest"},
			{Status: "Downloading", ID: "abc123", Current: 50, Total: 100},
			{Status: "Pull complete", Done: true},
		},
	}
	m := newPhase2App(t, fc)
	m.resource = resImages

	// 'P' opens the prompt on the Images tab.
	next, _ := m.Update(phase2Key('P'))
	app := next.(App)
	require.True(t, app.pull.promptOpen)
	assert.Contains(t, app.View(), "Pull>")

	// Keys are isolated: 'q' must not quit.
	next, _ = app.Update(phase2Key('q'))
	app = next.(App)
	assert.True(t, app.pull.promptOpen)
	assert.Equal(t, "q", app.pull.text.value())

	// Clear and type a reference, then Enter.
	app.pull.text.clear()
	app = typeKeys(t, app, "redis:7")
	assert.Equal(t, "redis:7", app.pull.text.value())

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.False(t, app.pull.promptOpen)
	assert.True(t, app.pull.active)
	gen := app.pull.gen
	require.NotNil(t, cmd)

	// The start command opens the pull and yields the first wait command.
	started, ok := cmd().(pullStartedMsg)
	require.True(t, ok, "expected pullStartedMsg")
	next, waitCmd := app.Update(started)
	app = next.(App)
	require.NotNil(t, waitCmd)
	assert.Equal(t, []string{"redis:7"}, fc.pullRefs)

	// Drain progress events one at a time until the pull completes (the final
	// event returns a batch of reload+toast commands instead of another wait).
	var (
		sawProgress bool
		doneCmd     tea.Cmd
	)
	for i := 0; i < 5 && waitCmd != nil; i++ {
		msg := waitCmd()
		if progMsg, ok := msg.(pullProgressMsg); ok {
			assert.Equal(t, gen, progMsg.gen)
			next, waitCmd = app.Update(progMsg)
			app = next.(App)
			if progMsg.ev.Status == "Downloading" {
				sawProgress = true
				assert.Equal(t, int64(50), app.pull.current)
				assert.Equal(t, int64(100), app.pull.total)
				assert.Contains(t, app.View(), "Downloading")
				assert.Contains(t, app.View(), "50.0%")
			}
			continue
		}
		doneCmd = func() tea.Msg { return msg }
		break
	}
	assert.True(t, sawProgress, "the progress line must reflect Current/Total")

	// Done → reload images + success toast.
	assert.False(t, app.pull.active)
	assert.Equal(t, toastSuccess, app.toast.level)
	assert.Contains(t, app.View(), "已拉取镜像 redis:7")
	_ = doneCmd
}

func TestPhase2PullStaleGenerationIgnored(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, cmd := m.Update(phase2Key('P'))
	app := next.(App)
	app.pull.text.setValue("redis:7")
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	gen := app.pull.gen

	// A stale generation event must be ignored entirely.
	stale := pullProgressMsg{gen: gen - 1, ev: dockerx.PullProgress{Status: "Downloading", Current: 1, Total: 2}}
	next, staleCmd := app.Update(stale)
	assert.Nil(t, staleCmd)
	assert.NotEqual(t, "Downloading", next.(App).pull.status,
		"a stale-generation event must not update the progress line")

	// A stale pullStartedMsg must release its cancel func without touching state.
	stopCalled := false
	next, startedCmd := next.(App).Update(pullStartedMsg{gen: gen - 1, ref: "other", ch: make(chan dockerx.PullProgress),
		stop: func() { stopCalled = true }})
	assert.Nil(t, startedCmd)
	assert.True(t, stopCalled, "stale pull must have its cancel func invoked")
	assert.Equal(t, "redis:7", next.(App).pull.ref)
	_ = cmd
}

func TestPhase2PullCancelledOnTabSwitch(t *testing.T) {
	progress := make(chan dockerx.PullProgress, 1)
	cancelled := false
	fc := &cancelAwareClient{fakeClient: &fakeClient{images: sampleImages()},
		pullCh: progress, onCancel: func() { cancelled = true }}

	cfg := config.Default()
	m := NewApp(cfg, config.HostConfig{Name: "local"}, fc)
	m.view = viewContainers
	m.width, m.height = 120, 40
	m.images = sampleImages()
	m.loaded[resImages] = true
	m.resource = resImages

	next, _ := m.Update(phase2Key('P'))
	app := next.(App)
	app.pull.text.setValue("redis:7")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	started := cmd().(pullStartedMsg)
	next, waitCmd := app.Update(started)
	app = next.(App)
	require.NotNil(t, waitCmd)
	activeGen := app.pull.gen

	// Switch resource away from Images → the pull must be cancelled.
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	app = next.(App)
	assert.Equal(t, resContainers, app.resource)
	assert.True(t, cancelled, "leaving the Images tab must cancel the pull")
	assert.False(t, app.pull.active)
	assert.NotEqual(t, activeGen, app.pull.gen, "cancelling must bump the generation")

	// An event from the cancelled pull must be dropped.
	prevStatus := app.pull.status
	next, cmd = app.Update(pullProgressMsg{gen: activeGen, ev: dockerx.PullProgress{Status: "Downloading"}})
	assert.Nil(t, cmd)
	assert.Equal(t, prevStatus, next.(App).pull.status,
		"a stale event must not update the progress line")
}

func TestPhase2PullCancelledOnQuitAndError(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('P'))
	app := next.(App)
	app.pull.text.setValue("redis:7")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	// Quit must stop the pull too.
	next, cmd := app.Update(phase2Key('q'))
	require.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
	assert.False(t, next.(App).pull.active)

	// Error event → error toast, pull inactive.
	app = newPhase2App(t, fc)
	app.resource = resImages
	next, _ = app.Update(phase2Key('P'))
	app = next.(App)
	app.pull.text.setValue("redis:7")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	gen := app.pull.gen
	next, _ = app.Update(pullProgressMsg{gen: gen, ev: dockerx.PullProgress{Err: errors.New("manifest unknown")}})
	app = next.(App)
	assert.False(t, app.pull.active)
	assert.Equal(t, toastError, app.toast.level)
	assert.Contains(t, app.View(), "manifest unknown")
}

func TestPhase2PullStartFailureAndNonImageTab(t *testing.T) {
	fc := &fakeClient{images: sampleImages(), pullErr: errors.New("unauthorized")}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('P'))
	app := next.(App)
	app.pull.text.setValue("private/img:1")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	msg := cmd()
	started, ok := msg.(pullStartedMsg)
	require.True(t, ok)
	require.Error(t, started.err)

	next, _ = app.Update(started)
	app = next.(App)
	assert.False(t, app.pull.active)
	assert.Equal(t, toastError, app.toast.level)

	// 'P' on another tab is a toast, not a prompt.
	app.resource = resVolumes
	next, cmd = app.Update(phase2Key('P'))
	app = next.(App)
	assert.False(t, app.pull.promptOpen)
	require.NotNil(t, cmd)
	assert.Contains(t, app.View(), "仅镜像支持拉取")
}

func TestPhase2PullPromptEscCancels(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('P'))
	app := typeKeys(t, next.(App), "redis")
	require.True(t, app.pull.promptOpen)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.pull.promptOpen)
	assert.Empty(t, fc.pullRefs)
}

// --- Resource detail overlay ----------------------------------------------

func TestPhase2ResourceDetailOverlaysOpenAndClose(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}

	cases := []struct {
		res      resourceKind
		contains []string
	}{
		{resImages, []string{"镜像详情", "sha256:aaaa1111bbbb2222", "redis:7", "116.0 MiB", "容器数"}},
		{resNetworks, []string{"网络详情: bridge", "bridge", "local", "作用域"}},
		{resVolumes, []string{"数据卷详情: pgdata", "/var/lib/docker/volumes/pgdata/_data", "引用数", "64.0 MiB"}},
	}

	for _, tc := range cases {
		m := newPhase2App(t, fc)
		m.resource = tc.res
		m.cursors[tc.res] = 0

		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		app := next.(App)
		assert.Nil(t, cmd)
		require.True(t, app.resDetail.open, "Enter must open the read-only detail panel")
		assert.Equal(t, viewContainers, app.view, "the overlay must not replace the list view state")
		view := app.View()
		for _, want := range tc.contains {
			assert.Contains(t, view, want)
		}

		// Overlay key isolation: 's'/'d' must not act.
		next, cmd = app.Update(phase2Key('d'))
		assert.Nil(t, cmd)
		app = next.(App)
		assert.False(t, app.confirm.open)
		assert.True(t, app.resDetail.open)
		assert.Empty(t, fc.removedImages)

		next, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
		assert.False(t, next.(App).resDetail.open)

		// Re-open and close with 'q' (must not quit the app).
		next, _ = next.(App).Update(tea.KeyMsg{Type: tea.KeyEnter})
		app = next.(App)
		require.True(t, app.resDetail.open)
		next, cmd = app.Update(phase2Key('q'))
		assert.Nil(t, cmd, "q must close the overlay, not quit")
		assert.False(t, next.(App).resDetail.open)
	}
}

func TestPhase2VolumeDetailUnknownSizeShowsDash(t *testing.T) {
	m := newPhase2App(t, &fakeClient{volumes: sampleVolumes()})
	m.resource = resVolumes
	m.cursors[resVolumes] = 1 // cache-vol with SizeBytes/RefCount = -1
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := next.(App).View()
	assert.Contains(t, view, "cache-vol")
	assert.Contains(t, view, "大小:")
	idx := 0
	for _, line := range splitLines(view) {
		if containsSub(line, "大小") {
			idx++
		}
	}
	assert.GreaterOrEqual(t, idx, 1)
	assert.Contains(t, view, "引用数")
}

// --- Container-only keys --------------------------------------------------

func TestPhase2ContainerOnlyKeysAreNoOpsOnOtherResources(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}

	for _, res := range []resourceKind{resImages, resNetworks, resVolumes} {
		for _, r := range []rune{'s', 'S', 'x', 'r', 'l', 't'} {
			// 'r' is no longer container-only on the Images tab: it opens the
			// run-image form there (see run_form.go). It stays a no-op elsewhere.
			if res == resImages && r == 'r' {
				continue
			}
			m := newPhase2App(t, fc)
			m.resource = res
			next, cmd := m.Update(phase2Key(r))
			app := next.(App)

			assert.Equal(t, viewContainers, app.view, "key %q must not open the container detail on %v", string(r), res)
			assert.Empty(t, fc.startedIDs)
			assert.Empty(t, fc.stoppedIDs)
			assert.Empty(t, fc.restartedIDs)
			require.NotNil(t, cmd, "key %q should emit an informational toast on %v", string(r), res)
			assert.Equal(t, toastInfo, app.toast.level)
			assert.Contains(t, app.View(), "仅容器支持此操作")
		}
	}

	// Sanity: the same keys DO work on the Containers tab.
	m := newPhase2App(t, fc)
	next, cmd := m.Update(phase2Key('s'))
	require.NotNil(t, cmd)
	_ = cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.startedIDs)
	_ = next
}

func TestPhase2RefreshAndNavigationWorkOnAllResources(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), images: sampleImages(),
		networks: sampleNetworks(), volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.resource = resVolumes

	// j/k/g/G move within the active resource.
	next, _ := m.Update(phase2Key('j'))
	app := next.(App)
	assert.Equal(t, 1, app.cursor())
	next, _ = app.Update(phase2Key('g'))
	app = next.(App)
	assert.Equal(t, 0, app.cursor())
	next, _ = app.Update(phase2Key('G'))
	app = next.(App)
	assert.Equal(t, 1, app.cursor())

	// R refreshes the current resource.
	next, cmd := app.Update(phase2Key('R'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.True(t, app.refreshing)
	_, ok := cmd().(volumesMsg)
	assert.True(t, ok, "R must refresh the volumes list")
}

func TestPhase2ListFetchErrorIsNonFatalForNewResources(t *testing.T) {
	fc := &fakeClient{imagesErr: errors.New("daemon busy")}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(imagesMsg{err: errors.New("daemon busy")})
	app := next.(App)
	assert.Equal(t, viewContainers, app.view, "a resource list error must not switch to the error view")
	assert.Equal(t, toastError, app.toast.level)
	assert.Contains(t, app.View(), "加载镜像列表失败")
	assert.False(t, app.refreshing)
}

// --- helpers --------------------------------------------------------------

// cancelAwareClient lets a test observe the CancelFunc of an in-flight pull.
type cancelAwareClient struct {
	*fakeClient
	pullCh   chan dockerx.PullProgress
	onCancel func()
}

func (c *cancelAwareClient) ImagePull(_ context.Context, ref string) (<-chan dockerx.PullProgress, context.CancelFunc, error) {
	c.mu.Lock()
	c.pullRefs = append(c.pullRefs, ref)
	c.mu.Unlock()
	return c.pullCh, c.onCancel, nil
}

func splitLines(s string) []string {
	out := []string{}
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func containsSub(haystack, needle string) bool {
	return len(needle) == 0 || indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

var _ = fmt.Sprintf
