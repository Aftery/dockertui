package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aftery/dockertui/internal/compose"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// composeTestDir creates a project directory containing a compose file.
func composeTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "compose.yaml"),
		[]byte("services:\n  web:\n    image: nginx:alpine\n"),
		0o644,
	))
	return dir
}

// newComposeApp builds a list-view App whose compose detection and service
// listing are fully stubbed, so no docker CLI is ever launched.
func newComposeApp(t *testing.T, startDir string, services []compose.Service) (App, *fakeClient, *int) {
	t.Helper()
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.composeStartDir = func() (string, error) { return startDir, nil }
	calls := 0
	m.composeList = func(context.Context, compose.Host, compose.Project) ([]compose.Service, error) {
		calls++
		return services, nil
	}
	return m, fc, &calls
}

// openComposeForTest presses C and applies the resulting list message.
func openComposeForTest(t *testing.T, m App) App {
	t.Helper()
	next, cmd := m.Update(phase2Key('C'))
	app := next.(App)
	require.True(t, app.compose.open)
	require.NotNil(t, cmd)
	next, _ = app.Update(cmd())
	return next.(App)
}

// runFirstComposeCmd runs the first command of a tea.Batch (the refresh is
// scheduled before the toast timer). A toast tick would otherwise block.
func runFirstComposeCmd(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		require.NotEmpty(t, batch)
		return batch[0]()
	}
	return msg
}

func TestComposeOpenMissingFileShowsCandidates(t *testing.T) {
	dir := t.TempDir() // no compose file
	m, _, _ := newComposeApp(t, dir, nil)

	next, cmd := m.Update(phase2Key('C'))
	app := next.(App)

	assert.Nil(t, cmd)
	assert.True(t, app.compose.open)
	assert.Contains(t, app.compose.err, "compose.yaml")
	assert.Contains(t, app.View(), "compose.yaml")
}

func TestComposeRetryDetectsAfterFailure(t *testing.T) {
	dir := t.TempDir() // no compose file yet
	m, _, calls := newComposeApp(t, dir, []compose.Service{{Name: "web"}})

	next, cmd := m.Update(phase2Key('C'))
	app := next.(App)
	require.Nil(t, cmd)
	require.True(t, app.compose.open)
	require.Contains(t, app.compose.err, "compose.yaml")
	require.Empty(t, app.compose.project.File)
	require.Equal(t, 0, *calls)

	// Creating the file makes the next r retry detection instead of listing an
	// empty project.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0o644))

	next, cmd = app.Update(phase2Key('r'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.Empty(t, app.compose.err)
	assert.NotEmpty(t, app.compose.project.File)
	assert.True(t, app.compose.loading)

	next, _ = app.Update(cmd())
	app = next.(App)
	assert.Equal(t, 1, *calls, "a successful retry must start the lister")
	assert.False(t, app.compose.loading)
	require.Len(t, app.compose.services, 1)
}

func TestComposeActionsIgnoredWithoutDetectedProject(t *testing.T) {
	dir := t.TempDir() // no compose file
	m, _, _ := newComposeApp(t, dir, nil)
	execCalls := 0
	m.composeExec = func(compose.Host, compose.Project, string) tea.Cmd {
		execCalls++
		return nil
	}

	next, cmd := m.Update(phase2Key('C'))
	app := next.(App)
	require.Nil(t, cmd)
	require.Contains(t, app.compose.err, "compose.yaml")

	for _, r := range []rune{'u', 'd'} {
		next, cmd = app.Update(phase2Key(r))
		app = next.(App)
		assert.Nil(t, cmd, "%q must not dispatch a command without a project", r)
		assert.False(t, app.confirm.open, "%q must not open a confirmation", r)
	}

	assert.Equal(t, 0, execCalls)
	assert.Contains(t, app.compose.err, "compose.yaml", "guidance must survive failed actions")
}

func TestComposeOpenLoadsServicesAndIsolatesKeys(t *testing.T) {
	dir := composeTestDir(t)
	services := []compose.Service{
		{Name: "web", State: "running", Image: "nginx:alpine", Ports: "8080->80/tcp"},
		{Name: "db", Image: "postgres:16"},
	}
	m, fc, calls := newComposeApp(t, dir, services)

	app := openComposeForTest(t, m)
	assert.Equal(t, 1, *calls)
	assert.False(t, app.compose.loading)
	require.Len(t, app.compose.services, 2)
	assert.Equal(t, "web", app.compose.services[0].Name)

	// s (start) and n (create) must not reach the list view.
	for _, r := range []rune{'s', 'n'} {
		next, cmd := app.Update(phase2Key(r))
		app = next.(App)
		assert.Nil(t, cmd)
		assert.True(t, app.compose.open)
	}
	assert.Empty(t, fc.startedIDs)
	assert.False(t, app.createForm.open)

	// d opens the compose-down confirmation, not the container remove dialog.
	next, cmd := app.Update(phase2Key('d'))
	app = next.(App)
	assert.Nil(t, cmd)
	assert.True(t, app.confirm.open)
	assert.Equal(t, confirmComposeDown, app.confirm.action)
	assert.Empty(t, fc.removedIDs)
	next, _ = app.Update(phase2Key('n'))
	app = next.(App)
	assert.False(t, app.confirm.open)

	// q closes the overlay instead of quitting the application.
	next, cmd = app.Update(phase2Key('q'))
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.compose.open)
}

func TestComposeUpDispatchesWithoutConfirm(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)

	var actions []string
	app.composeExec = func(_ compose.Host, p compose.Project, action string) tea.Cmd {
		actions = append(actions, action)
		return func() tea.Msg {
			return composeDoneMsg{gen: app.compose.gen, action: action, project: p}
		}
	}

	next, cmd := app.Update(phase2Key('u'))
	app = next.(App)

	require.NotNil(t, cmd)
	assert.False(t, app.confirm.open, "up must not ask for confirmation")
	assert.Equal(t, []string{"up"}, actions)

	done, ok := cmd().(composeDoneMsg)
	require.True(t, ok, "expected composeDoneMsg, got %T", done)
	assert.Equal(t, "up", done.action)
}

func TestComposeActionArgsPrependDockerExecutable(t *testing.T) {
	h := compose.Host{
		Endpoint: "tcp://10.0.0.5:2376",
		TLS:      true,
		CACert:   "/ca.pem",
		Cert:     "/cert.pem",
		Key:      "/key.pem",
	}
	p := compose.Project{Dir: "/app", File: "/app/compose.yaml"}

	for _, action := range []string{"up", "down"} {
		args, err := composeActionArgs(h, p, action)
		require.NoError(t, err)
		require.NotEmpty(t, args)
		assert.Equal(t, "docker", args[0], "runner executes args[0]; it must be the docker executable")
		assert.Contains(t, args, action)
		assert.Contains(t, args, "compose")
		assert.Less(t, argsIndexOf(args, "--host"), argsIndexOf(args, "compose"),
			"global flags must precede the compose subcommand")
	}

	_, err := composeActionArgs(h, p, "restart")
	require.Error(t, err)
}

func argsIndexOf(items []string, want string) int {
	for i, item := range items {
		if item == want {
			return i
		}
	}
	return -1
}

func TestComposeDownRequiresConfirm(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)

	var actions []string
	app.composeExec = func(_ compose.Host, p compose.Project, action string) tea.Cmd {
		actions = append(actions, action)
		return func() tea.Msg {
			return composeDoneMsg{gen: app.compose.gen, action: action, project: p}
		}
	}

	next, cmd := app.Update(phase2Key('d'))
	app = next.(App)
	assert.Nil(t, cmd)
	require.True(t, app.confirm.open)
	assert.Equal(t, confirmComposeDown, app.confirm.action)
	assert.Contains(t, app.confirm.message, "docker compose down")
	assert.Contains(t, app.confirm.message, app.compose.project.Dir)
	assert.Contains(t, app.confirm.warning, "卷")
	assert.Empty(t, actions)

	next, cmd = app.Update(phase2Key('n'))
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.confirm.open)
	assert.Empty(t, actions, "cancelling must not run compose down")

	next, _ = app.Update(phase2Key('d'))
	app = next.(App)
	require.True(t, app.confirm.open)
	next, cmd = app.Update(phase2Key('y'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.False(t, app.confirm.open)
	assert.Equal(t, []string{"down"}, actions)
	assert.True(t, app.compose.open, "the compose view stays open behind the dialog")
}

func TestComposeFailureOpensOutputOverlay(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)

	next, cmd := app.Update(composeDoneMsg{
		gen:      app.compose.gen,
		action:   "down",
		project:  app.compose.project,
		stderr:   "compose boom",
		exitCode: 2,
		err:      errors.New("exit status 2"),
	})
	app = next.(App)

	require.NotNil(t, cmd, "a failed command still refreshes the service list")
	assert.True(t, app.execOutput.open)
	assert.Equal(t, "Compose 命令输出", app.execOutput.heading)

	view := app.View()
	assert.Contains(t, view, "Compose 命令输出")
	assert.Contains(t, view, "compose boom")
}

func TestComposeSuccessRefreshesAndToasts(t *testing.T) {
	dir := composeTestDir(t)
	m, _, calls := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)
	require.Equal(t, 1, *calls)

	next, cmd := app.Update(composeDoneMsg{
		gen:     app.compose.gen,
		action:  "up",
		project: app.compose.project,
	})
	app = next.(App)

	require.NotNil(t, cmd)
	assert.Contains(t, app.View(), "compose up 完成")

	msg := runFirstComposeCmd(t, cmd)
	assert.IsType(t, composeListMsg{}, msg)
	assert.Equal(t, 2, *calls, "success must reload the service list")
}

func TestComposeStaleListIsDropped(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)
	original := app.compose.services

	next, _ := app.Update(composeListMsg{
		gen:      app.compose.gen - 1,
		project:  app.compose.project,
		services: []compose.Service{{Name: "stale"}},
	})
	app = next.(App)

	assert.Equal(t, original, app.compose.services, "a stale generation must not replace services")
}

func TestComposeDoneAfterCloseIsIgnored(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)

	next, _ := app.Update(phase2Key('q'))
	app = next.(App)
	require.False(t, app.compose.open)
	gen := app.compose.gen
	toastID := app.toast.id

	next, cmd := app.Update(composeDoneMsg{
		gen:      gen,
		action:   "up",
		stderr:   "boom",
		exitCode: 1,
		err:      errors.New("exit status 1"),
	})
	app = next.(App)

	assert.Nil(t, cmd, "a done message after close must not schedule a refresh or toast")
	assert.False(t, app.execOutput.open, "a done message after close must not open the output overlay")
	assert.Equal(t, toastID, app.toast.id)
	assert.Equal(t, gen, app.compose.gen)
	assert.Empty(t, app.compose.err)
}

func TestComposeDoneBumpsGenToDropInFlightList(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)
	oldGen := app.compose.gen
	original := app.compose.services

	next, cmd := app.Update(composeDoneMsg{
		gen:     oldGen,
		action:  "up",
		project: app.compose.project,
	})
	app = next.(App)
	require.NotNil(t, cmd)
	assert.Equal(t, oldGen+1, app.compose.gen, "finishing a command must invalidate pre-command results")
	assert.True(t, app.compose.loading)

	// A list result that was already in flight before the command finished.
	next, _ = app.Update(composeListMsg{
		gen:      oldGen,
		project:  app.compose.project,
		services: []compose.Service{{Name: "stale"}},
	})
	app = next.(App)
	assert.Equal(t, original, app.compose.services, "pre-command list results must be dropped")
	assert.True(t, app.compose.loading, "the dropped result must not clear loading")
}

func TestComposeStaleDoneIsDropped(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)
	staleGen := app.compose.gen

	// Bump the generation so staleGen is a non-zero, older generation.
	next, _ := app.Update(phase2Key('r'))
	app = next.(App)
	require.NotEqual(t, staleGen, app.compose.gen)
	toastID := app.toast.id

	next, cmd := app.Update(composeDoneMsg{
		gen:      staleGen,
		action:   "up",
		stderr:   "boom",
		exitCode: 1,
		err:      errors.New("exit status 1"),
	})
	app = next.(App)

	assert.Nil(t, cmd)
	assert.False(t, app.execOutput.open)
	assert.Equal(t, toastID, app.toast.id)
	assert.NotEqual(t, staleGen, app.compose.gen, "a stale done message must not bump the generation")
}

func TestComposeMouseDoesNotLeak(t *testing.T) {
	dir := composeTestDir(t)
	m, _, _ := newComposeApp(t, dir, []compose.Service{{Name: "web", State: "running"}})
	app := openComposeForTest(t, m)

	assert.True(t, app.modalOpen())
	next, cmd := app.Update(tea.MouseMsg{
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonWheelDown,
	})
	assert.Nil(t, cmd)
	assert.True(t, next.(App).modalOpen())
	assert.Equal(t, 0, next.(App).cursors[resContainers], "mouse must not move the list under the compose overlay")
}

func TestComposeRenderShowsServices(t *testing.T) {
	dir := composeTestDir(t)
	services := []compose.Service{
		{Name: "web", State: "running", Image: "nginx:alpine", Ports: "8080->80/tcp"},
		{Name: "db", Image: "postgres:16"},
	}
	m, _, _ := newComposeApp(t, dir, services)
	app := openComposeForTest(t, m)

	view := app.View()
	assert.Contains(t, view, "Compose")
	assert.Contains(t, view, app.compose.project.Dir)
	assert.Contains(t, view, "(compose.yaml)")
	assert.Contains(t, view, "web")
	assert.Contains(t, view, "running")
	assert.Contains(t, view, "未启动")
	assert.Contains(t, view, "nginx:alpine")
	assert.Contains(t, view, "8080->80/tcp")
	assert.Contains(t, view, "u:up")
}
