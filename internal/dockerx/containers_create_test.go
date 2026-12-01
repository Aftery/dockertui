package dockerx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const createdContainerID = "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"

func createResponseBody() string {
	return "{\"Id\":\"" + createdContainerID + "\",\"Warnings\":[]}"
}

func TestContainerCreateWithHTTPTest(t *testing.T) {
	var (
		gotCreateMethod string
		gotCreatePath   string
		gotCreateName   string
		gotCreateBody   map[string]any
		gotInspectPath  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			gotCreateMethod = r.Method
			gotCreatePath = r.URL.Path
			gotCreateName = r.URL.Query().Get("name")
			_ = json.NewDecoder(r.Body).Decode(&gotCreateBody)
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/containers/"+createdContainerID+"/json") && r.Method == http.MethodGet:
			gotInspectPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{
					ID:      createdContainerID,
					Name:    "/redis-run",
					Created: "2026-12-01T10:00:00Z",
					Image:   "sha256:deadbeef",
					State: &container.State{
						Status: "created",
					},
				},
				Config: &container.Config{Image: "redis:7"},
				NetworkSettings: &container.NetworkSettings{
					NetworkSettingsBase: container.NetworkSettingsBase{
						Ports: nat.PortMap{
							nat.Port("6379/tcp"): []nat.PortBinding{},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	summary, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{
		Name:     "redis-run",
		ImageRef: "redis:7",
	})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, gotCreateMethod)
	assert.True(t, strings.HasSuffix(gotCreatePath, "/containers/create"), "unexpected create path %q", gotCreatePath)
	assert.Equal(t, "redis-run", gotCreateName, "container name must be passed as the name query parameter")
	assert.Equal(t, "redis:7", gotCreateBody["Image"], "image ref must be sent in the create body")
	assert.True(t, strings.HasSuffix(gotInspectPath, "/containers/"+createdContainerID+"/json"),
		"summary must be completed by an inspect call, got %q", gotInspectPath)

	assert.Equal(t, createdContainerID, summary.ID)
	assert.Equal(t, "abcdef123456", summary.ShortID)
	assert.Equal(t, "redis-run", summary.Name)
	assert.Equal(t, "redis:7", summary.Image)
	assert.Equal(t, "created", summary.State)
	assert.False(t, summary.Created.IsZero(), "created timestamp must be parsed from inspect")
	require.Len(t, summary.Ports, 1)
	assert.Equal(t, uint16(6379), summary.Ports[0].PrivatePort)
}

func TestContainerCreateEmptyNameWithHTTPTest(t *testing.T) {
	var gotCreateName string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			gotCreateName = r.URL.Query().Get("name")
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/containers/"+createdContainerID+"/json"):
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{
					ID:   createdContainerID,
					Name: "/daemon-generated-name",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	summary, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{ImageRef: "alpine:3.20"})
	require.NoError(t, err)

	assert.Equal(t, "", gotCreateName, "empty name must be sent as an empty name, letting the daemon generate one")
	assert.Equal(t, createdContainerID, summary.ID)
	assert.Equal(t, "daemon-generated-name", summary.Name, "name must come from inspect when the daemon generates it")
}

func TestContainerCreateInspectFailureFallsBackToMinimalSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("{\"message\":\"inspect exploded\"}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	summary, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{
		Name:     "fallback-c",
		ImageRef: "busybox:latest",
	})
	require.NoError(t, err, "inspect failure must not surface as a create error")

	assert.Equal(t, createdContainerID, summary.ID, "the created container ID must never be lost")
	assert.Equal(t, "abcdef123456", summary.ShortID)
	assert.Equal(t, "fallback-c", summary.Name)
	assert.Equal(t, "busybox:latest", summary.Image)
	assert.Equal(t, "created", summary.State)
	assert.Empty(t, summary.Ports)
}

func TestContainerCreateInspectFailureWithoutNameUsesShortID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("{\"message\":\"boom\"}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	summary, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{ImageRef: "busybox:latest"})
	require.NoError(t, err)
	assert.Equal(t, createdContainerID, summary.ID)
	assert.Equal(t, "abcdef123456", summary.Name, "fallback name must be the short ID when the user gave no name")
}

func TestContainerCreateDaemonErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("{\"message\":\"No such image: ghost:latest\"}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	summary, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{ImageRef: "ghost:latest"})
	require.Error(t, err)
	assert.Empty(t, summary.ID, "no summary must be returned on create failure")

	assert.Contains(t, err.Error(), "create container from image ghost:latest")
	assert.Contains(t, err.Error(), srv.URL)
	assert.Contains(t, err.Error(), "No such image", "the daemon message must survive the wrap")
}

type capturedCreateRequest struct {
	method string
	path   string
	name   string
	body   map[string]any
}

func newCreateCaptureServer(t *testing.T, got *capturedCreateRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			got.method = r.Method
			got.path = r.URL.Path
			got.name = r.URL.Query().Get("name")
			_ = json.NewDecoder(r.Body).Decode(&got.body)
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/json"):
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{
					ID:   createdContainerID,
					Name: "/web",
				},
			})
		case strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func firstHostPort(t *testing.T, portBindings map[string]any, key string) string {
	t.Helper()
	list, ok := portBindings[key].([]any)
	require.True(t, ok, "missing port binding for %s", key)
	require.NotEmpty(t, list)
	binding := list[0].(map[string]any)
	return binding["HostPort"].(string)
}

func TestContainerCreateMapsFullOptions(t *testing.T) {
	var got capturedCreateRequest
	srv := newCreateCaptureServer(t, &got)
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{
		Name:     "web",
		ImageRef: "nginx:1.27",
		Env:      []string{"APP_ENV=prod", "EMPTY="},
		Entrypoint: []string{
			"/bin/sh", "-c",
		},
		Ports: []PortMapping{
			{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"},
			{HostPort: "", ContainerPort: "53", Protocol: "udp"},
			{HostPort: "3868", ContainerPort: "3868", Protocol: "sctp"},
		},
		Mounts: []MountSpec{
			{Source: "/data", Target: "/data", ReadOnly: true},
			{Source: "appvol", Target: "/var/lib/app"},
		},
		RestartPolicy: "on-failure:3",
		Network:       "appnet",
	})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "web", got.name)
	assert.Equal(t, []any{"APP_ENV=prod", "EMPTY="}, got.body["Env"])
	assert.Equal(t, []any{"/bin/sh", "-c"}, got.body["Entrypoint"])

	exposed, ok := got.body["ExposedPorts"].(map[string]any)
	require.True(t, ok, "ExposedPorts must be present")
	assert.Contains(t, exposed, "80/tcp")
	assert.Contains(t, exposed, "53/udp")
	assert.Contains(t, exposed, "3868/sctp")

	hc, ok := got.body["HostConfig"].(map[string]any)
	require.True(t, ok, "HostConfig must be present")
	pb, ok := hc["PortBindings"].(map[string]any)
	require.True(t, ok, "PortBindings must be present")
	assert.Equal(t, "8080", firstHostPort(t, pb, "80/tcp"))
	assert.Equal(t, "", firstHostPort(t, pb, "53/udp"))
	assert.Equal(t, "3868", firstHostPort(t, pb, "3868/sctp"))

	assert.Equal(t, []any{"/data:/data:ro", "appvol:/var/lib/app"}, hc["Binds"])
	assert.Equal(t, map[string]any{"Name": "on-failure", "MaximumRetryCount": float64(3)}, hc["RestartPolicy"])
	assert.Equal(t, "appnet", hc["NetworkMode"])
}

func TestContainerCreateDefaultsRestartPolicy(t *testing.T) {
	var got capturedCreateRequest
	srv := newCreateCaptureServer(t, &got)
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{ImageRef: "alpine:3.20"})
	require.NoError(t, err)

	hc, ok := got.body["HostConfig"].(map[string]any)
	require.True(t, ok, "HostConfig must be present")
	assert.Equal(t, map[string]any{"Name": "no", "MaximumRetryCount": float64(0)}, hc["RestartPolicy"])
	assert.Nil(t, hc["PortBindings"], "no ports means nil PortBindings")
	assert.Nil(t, hc["Binds"], "no mounts means nil Binds")
	assert.Nil(t, got.body["Env"], "no env means nil Env")
	assert.Nil(t, got.body["Entrypoint"], "no entrypoint means nil Entrypoint")
}
