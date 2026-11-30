package compose

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func absPath(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	require.NoError(t, err)
	return abs
}

func TestDetectUsesFirstExistingCandidate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "docker-compose.yml", "services: {}\n")
	writeFile(t, dir, "compose.yml", "services: {}\n")
	want := writeFile(t, dir, "compose.yaml", "services: {}\n")

	got, err := Detect(dir, "")
	require.NoError(t, err)
	assert.Equal(t, Project{Dir: absPath(t, dir), File: absPath(t, want)}, got)
}

func TestDetectResolvesRelativeOverride(t *testing.T) {
	dir := t.TempDir()
	want := writeFile(t, dir, filepath.Join("deploy", "compose.yaml"), "services: {}\n")

	got, err := Detect(dir, filepath.Join("deploy", "compose.yaml"))
	require.NoError(t, err)
	assert.Equal(t, Project{
		Dir:  absPath(t, filepath.Dir(want)),
		File: absPath(t, want),
	}, got)
}

func TestDetectOverrideMissingNamesPath(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing", "compose.yaml")

	_, err := Detect(dir, filepath.Join("missing", "compose.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), missing)
}

func TestDetectOverrideRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "deploy"), 0o755))

	_, err := Detect(dir, "deploy")
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(dir, "deploy"))
	assert.Contains(t, err.Error(), "regular file")
}

func TestDetectMissingReportsCandidates(t *testing.T) {
	_, err := Detect(t.TempDir(), "")
	require.Error(t, err)
	for _, name := range []string{
		"compose.yaml",
		"compose.yml",
		"docker-compose.yaml",
		"docker-compose.yml",
		"compose_file",
	} {
		assert.Contains(t, err.Error(), name)
	}
}

func TestGlobalArgsLocalAndTLS(t *testing.T) {
	assert.Empty(t, GlobalArgs(Host{}))

	assert.Equal(t, []string{"--host", "tcp://10.0.0.5:2376"}, GlobalArgs(Host{Endpoint: "tcp://10.0.0.5:2376"}))

	h := Host{
		Endpoint: "tcp://10.0.0.5:2376",
		TLS:      true,
		CACert:   "/ca.pem",
		Cert:     "/cert.pem",
		Key:      "/key.pem",
	}
	assert.Equal(t, []string{
		"--host", "tcp://10.0.0.5:2376",
		"--tlsverify",
		"--tlscacert", "/ca.pem",
		"--tlscert", "/cert.pem",
		"--tlskey", "/key.pem",
	}, GlobalArgs(h))
}

func TestCommandArgsPlaceGlobalFlagsBeforeCompose(t *testing.T) {
	h := Host{
		Endpoint: "tcp://10.0.0.5:2376",
		TLS:      true,
		CACert:   "/ca.pem",
		Cert:     "/cert.pem",
		Key:      "/key.pem",
	}
	p := Project{Dir: "/work", File: "/work/compose.yaml"}
	global := GlobalArgs(h)

	assert.Equal(t, append(append([]string{}, global...),
		"compose", "-f", "/work/compose.yaml", "config", "--services"), ServicesArgs(h, p))
	assert.Equal(t, append(append([]string{}, global...),
		"compose", "-f", "/work/compose.yaml", "ps", "--all", "--format", "json"), PSArgs(h, p))
	assert.Equal(t, append(append([]string{}, global...),
		"compose", "-f", "/work/compose.yaml", "up", "-d"), UpArgs(h, p))
	assert.Equal(t, append(append([]string{}, global...),
		"compose", "-f", "/work/compose.yaml", "down"), DownArgs(h, p))

	args := ServicesArgs(h, p)
	require.Len(t, args, 14)
	assert.Equal(t, "compose", args[9], "global flags must come before the compose subcommand")
	assert.NotContains(t, ServicesArgs(Host{}, p), "--host")
}

func TestParseServicesTrimsAndDropsBlank(t *testing.T) {
	got := ParseServices("web\n  worker  \n\n\tdb\r\n")
	assert.Equal(t, []string{"web", "worker", "db"}, got)
	assert.Empty(t, ParseServices(" \n\n"))
}

const psArray = `[
  {"Service":"web","State":"running","Image":"nginx:alpine","Publishers":[
    {"TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"},
    {"TargetPort":443,"PublishedPort":443,"Protocol":"tcp"}]},
  {"Service":"db","State":"exited","Image":"postgres:16","Publishers":[
    {"TargetPort":5432,"PublishedPort":0,"Protocol":"tcp"}]}
]`

const psNDJSON = `{"Service":"web","State":"running","Image":"nginx:alpine","Publishers":[
  {"TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"},
  {"TargetPort":443,"PublishedPort":443,"Protocol":"tcp"}]}
{"Service":"db","State":"exited","Image":"postgres:16","Publishers":[
  {"TargetPort":5432,"PublishedPort":0,"Protocol":"tcp"}]}
`

func TestParsePSAcceptsArrayAndNDJSON(t *testing.T) {
	want := map[string]ServiceState{
		"web": {State: "running", Image: "nginx:alpine", Ports: "8080->80/tcp, 443->443/tcp"},
		"db":  {State: "exited", Image: "postgres:16", Ports: "5432/tcp"},
	}

	fromArray, err := ParsePS(psArray)
	require.NoError(t, err)
	assert.Equal(t, want, fromArray)

	fromNDJSON, err := ParsePS(psNDJSON)
	require.NoError(t, err)
	assert.Equal(t, want, fromNDJSON)
}

func TestParsePSMergesDuplicateContainersByStatePriority(t *testing.T) {
	in := `{"Service":"web","State":"exited","Image":"","Publishers":[]}
{"Service":"web","State":"running","Image":"nginx:alpine","Publishers":[{"TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"}]}
{"Service":"web","State":"restarting","Image":"nginx:alpine","Publishers":[{"TargetPort":80,"PublishedPort":8081,"Protocol":"tcp"}]}
`

	got, err := ParsePS(in)
	require.NoError(t, err)
	assert.Equal(t, map[string]ServiceState{
		"web": {State: "running", Image: "nginx:alpine", Ports: "8080->80/tcp"},
	}, got)
}

func TestParsePSRejectsInvalidJSON(t *testing.T) {
	_, err := ParsePS("not json")
	require.Error(t, err)
}

func TestMergeServicesPrefersRunningAndFormatsPorts(t *testing.T) {
	// One service has several containers: exited first, running second.
	in := `{"Service":"web","State":"exited","Image":"","Publishers":[]}
{"Service":"web","State":"running","Image":"nginx:alpine","Publishers":[
  {"TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"},
  {"TargetPort":443,"PublishedPort":443,"Protocol":"tcp"}]}
{"Service":"worker","State":"created","Image":"myapp:1.2","Publishers":[]}
`
	states, err := ParsePS(in)
	require.NoError(t, err)

	got := MergeServices([]string{"web", "worker", "db"}, states)
	require.Len(t, got, 3)

	assert.Equal(t, Service{
		Name: "web", State: "running", Image: "nginx:alpine",
		Ports: "8080->80/tcp, 443->443/tcp",
	}, got[0])
	assert.Equal(t, Service{Name: "worker", State: "created", Image: "myapp:1.2"}, got[1])
	assert.Equal(t, Service{Name: "db"}, got[2], "missing service means not created")
}

// installFakeDocker puts a stub docker executable first in PATH. The stub runs
// body with the shell and is skipped on platforms without sh.
func installFakeDocker(t *testing.T, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake docker stub uses a POSIX shell")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "docker")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestListIsFatalWhenServicesFail(t *testing.T) {
	installFakeDocker(t, `echo "compose plugin missing" >&2; exit 1`)
	ctx := context.Background()

	got, err := List(ctx, Host{}, Project{Dir: "/work", File: "/work/compose.yaml"})
	require.Error(t, err)
	assert.Nil(t, got)
	assert.Contains(t, err.Error(), "compose plugin missing")
}

func TestListReportsMissingDockerCLI(t *testing.T) {
	// An empty PATH guarantees LookPath cannot find docker.
	t.Setenv("PATH", t.TempDir())

	got, err := List(context.Background(), Host{}, Project{Dir: "/work", File: "/work/compose.yaml"})
	require.Error(t, err)
	assert.Nil(t, got)
	assert.Contains(t, err.Error(), "未找到 docker CLI，请先安装 Docker")
}

func TestListKeepsNamesWhenPSFails(t *testing.T) {
	installFakeDocker(t, `case "$*" in
  *" config --services") printf 'web\nworker\n' ;;
  *" ps --all --format json") echo "ps exploded" >&2; exit 1 ;;
  *) exit 2 ;;
esac`)
	ctx := context.Background()

	got, err := List(ctx, Host{}, Project{Dir: "/work", File: "/work/compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []Service{{Name: "web"}, {Name: "worker"}}, got)
}

func TestListMergesServicesAndState(t *testing.T) {
	installFakeDocker(t, `case "$*" in
  *" config --services") printf 'web\nworker\n' ;;
  *" ps --all --format json") echo '{"Service":"web","State":"running","Image":"nginx:alpine","Publishers":[{"TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"}]}' ;;
  *) exit 2 ;;
esac`)
	ctx := context.Background()

	got, err := List(ctx, Host{}, Project{Dir: "/work", File: "/work/compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []Service{
		{Name: "web", State: "running", Image: "nginx:alpine", Ports: "8080->80/tcp"},
		{Name: "worker"},
	}, got)
}
