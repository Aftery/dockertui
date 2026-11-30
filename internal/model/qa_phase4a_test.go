package model

import (
	"errors"
	"io"
	"testing"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQAPhase4APruneModalQAndDKeysDoNotQuitOrDelete drives the key-isolation
// contract harder than the existing suite: q (quit), d (remove), p (prune),
// E (events) and ctrl+r (refresh) must all be swallowed by the open modal,
// leaving no side effects on the fake client.
func TestQAPhase4APruneModalQAndDKeysDoNotQuitOrDelete(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, _ := m.Update(phase2Key('p'))
	app := next.(App)
	require.True(t, app.pruneModal.open)

	for _, r := range []rune{'q', 'd', 'p', 'E', 'r', 's', 'l', 't'} {
		next, cmd := app.Update(phase2Key(r))
		app = next.(App)
		assert.Nil(t, cmd, "key %q must be captured while the prune modal is open", string(r))
		assert.True(t, app.pruneModal.open, "key %q must not close the prune modal", string(r))
	}

	assert.Empty(t, fc.removedIDs, "d inside the modal must not remove containers")
	assert.Empty(t, fc.systemPruneOpts, "p inside the modal must not dispatch another prune")
	assert.Len(t, app.pruneModal.selected, int(prCount))
}

// TestQAPhase4AVolumeCreateEmptyNameRejectedWithoutClientCall mirrors the
// network-side validation test for the volume form: Enter on an empty name
// must set the inline error and never reach the backend.
func TestQAPhase4AVolumeCreateEmptyNameRejectedWithoutClientCall(t *testing.T) {
	fc := &fakeClient{volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.resource = resVolumes

	next, _ := m.Update(phase2Key('n'))
	app := next.(App)
	require.True(t, app.createForm.open)
	require.Equal(t, createVolume, app.createForm.kind)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.Nil(t, cmd, "empty name must not dispatch a create command")
	assert.Contains(t, app.View(), "名称不能为空")
	assert.Empty(t, fc.createdVolumes, "no VolumeCreate call may happen for an empty name")

	// Whitespace-only input is trimmed to empty and rejected too.
	app = typeKeys(t, app, "   ")
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.Contains(t, app.View(), "名称不能为空")
	assert.Empty(t, fc.createdVolumes)
}

// TestQAPhase4ABuildCancelBumpsGenerationAndDropsLateProgress verifies that a
// cancelled build (e.g. before host switch) invalidates its generation so late
// progress frames are dropped instead of resurrecting a finished build.
func TestQAPhase4ABuildCancelBumpsGenerationAndDropsLateProgress(t *testing.T) {
	old := tarBuildContext
	defer func() { tarBuildContext = old }()
	tarBuildContext = func(string) (io.ReadCloser, error) { return nopCloser{}, nil }

	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('b'))
	app := next.(App)
	app = typeKeys(t, app, "/tmp/ctx")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	app = typeKeys(t, app, "t:1")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	startMsg := cmd().(buildStartedMsg)
	gen := startMsg.gen
	next, _ = app.Update(startMsg)
	app = next.(App)
	require.True(t, app.build.active)

	// Simulate the cancel path (tab switch / host switch call build.stop()).
	app.build.stop()
	require.False(t, app.build.active)
	require.NotEqual(t, gen, app.build.gen, "stop must bump the build generation")

	// A late progress frame from the old generation must be a no-op.
	next, cmd = app.Update(buildProgressMsg{gen: gen, ev: BuildProgress{Status: "late frame", ID: "x"}})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.NotEqual(t, "late frame", app.build.status)
	assert.False(t, app.build.active)

	// A late Done frame must not trigger a refresh or resurrect the build.
	next, cmd = app.Update(buildProgressMsg{gen: gen, done: true})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.build.active)
}

// TestQAPhase4ADiskUsageBackfillPreservesUnknownAndZero pins backfill semantics
// that the happy-path test does not cover: only positive sizes are copied, so
// unknown (-1) and zero entries keep their previous displayed value.
func TestQAPhase4ADiskUsageBackfillPreservesUnknownAndZero(t *testing.T) {
	fc := &fakeClient{}
	m := newPhase2App(t, fc)
	m.volumes = []dockerx.VolumeSummary{
		{Name: "known", SizeBytes: -1},
		{Name: "unknown", SizeBytes: -1},
		{Name: "had-value", SizeBytes: 123},
	}
	m.images = []dockerx.ImageSummary{
		{ID: "sha256:aaaa1111bbbb2222", ShortID: "aaaa1111bbbb", Size: 100},
	}

	m.backfillDiskUsage(DiskUsageReport{
		Volumes: []dockerx.VolumeSummary{
			{Name: "known", SizeBytes: 4096},
			{Name: "unknown", SizeBytes: -1}, // daemon could not measure it
			{Name: "had-value", SizeBytes: 0},
		},
		Images: []dockerx.ImageSummary{
			{ID: "sha256:aaaa1111bbbb2222", ShortID: "aaaa1111bbbb", Size: 0}, // not backfilled
		},
	})

	assert.Equal(t, int64(4096), m.volumes[0].SizeBytes)
	assert.Equal(t, int64(-1), m.volumes[1].SizeBytes, "negative df size must not overwrite -1")
	assert.Equal(t, int64(123), m.volumes[2].SizeBytes, "zero df size must not clobber a previous value")
	assert.Equal(t, int64(100), m.images[0].Size, "non-positive df size must not overwrite")
}

// TestQAPhase4ADiskUsageErrorToastsWithoutBackfill checks that a failed /system/df
// call leaves volumes/images untouched and surfaces an error toast.
func TestQAPhase4ADiskUsageErrorToastsWithoutBackfill(t *testing.T) {
	fc := &fakeClient{
		volumes:        []dockerx.VolumeSummary{{Name: "pgdata", SizeBytes: -1}},
		diskUsageErr:   errors.New("df unavailable"),
		diskUsageCalls: 0,
	}
	m := newPhase2App(t, fc)
	m.resource = resVolumes

	next, cmd := m.Update(phase2Key('D'))
	require.NotNil(t, cmd)
	app := next.(App)

	duMsg := cmd().(diskUsageResultMsg) // execute the command (this triggers the backend call)
	require.Error(t, duMsg.err)
	assert.Equal(t, 1, fc.diskUsageCalls, "D must call DiskUsage exactly once per press")

	next, _ = app.Update(duMsg)
	app = next.(App)
	assert.Contains(t, app.View(), "获取磁盘用量失败")
	assert.Equal(t, int64(-1), app.volumes[0].SizeBytes, "failed df must not mutate volumes")
	assert.Nil(t, app.diskUsage)
}

// TestQAPhase4ADiskUsageStaleHostGenDropped verifies that a df result from a
// previous host generation is dropped instead of backfilled into the new host.
func TestQAPhase4ADiskUsageStaleHostGenDropped(t *testing.T) {
	fc := &fakeClient{
		volumes: []dockerx.VolumeSummary{{Name: "pgdata", SizeBytes: -1}},
	}
	m := newPhase2App(t, fc)
	m.resource = resVolumes
	m.hostGen = 7

	m.handleDiskUsageResult(diskUsageResultMsg{
		hostGen: 6, // stale
		report: DiskUsageReport{
			Volumes: []dockerx.VolumeSummary{{Name: "pgdata", SizeBytes: 999}},
		},
	})

	assert.Equal(t, int64(-1), m.volumes[0].SizeBytes, "stale hostGen df must not backfill")
	assert.Nil(t, m.diskUsage)
}
