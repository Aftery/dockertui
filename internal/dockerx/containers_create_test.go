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
