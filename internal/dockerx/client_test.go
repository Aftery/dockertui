package dockerx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aftery/dockertui/internal/config"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientPingAndListContainersWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			resp := []container.Summary{
				{
					ID:      "abcdef1234567890",
					Names:   []string{"/web-app"},
					Image:   "nginx:latest",
					State:   "running",
					Status:  "Up 2 hours",
					Created: 1700000000,
					Ports: []container.Port{
						{IP: "0.0.0.0", PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli, err := New(Options{
		Host: config.HostConfig{
			Name: "test",
			URL:  srv.URL,
		},
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx := context.Background()
	require.NoError(t, cli.Ping(ctx))

	list, err := cli.ListContainers(ctx, true)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "abcdef123456", list[0].ShortID)
	assert.Equal(t, "web-app", list[0].Name)
	assert.Equal(t, "nginx:latest", list[0].Image)
	assert.Equal(t, "running", list[0].State)
	assert.Equal(t, "Up 2 hours", list[0].Status)
	require.Len(t, list[0].Ports, 1)
	assert.Equal(t, uint16(8080), list[0].Ports[0].PublicPort)
}

func TestNewExplicitHostIgnoresEnvTLSVerify(t *testing.T) {
	t.Setenv("DOCKER_TLS_VERIFY", "1")
	t.Setenv("DOCKER_CERT_PATH", "/nonexistent/certs")

	cli, err := New(Options{
		Host: config.HostConfig{
			Name: "local",
			URL:  "unix:///var/run/docker.sock",
		},
		UseEnv: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "unix:///var/run/docker.sock", cli.Endpoint())
	_ = cli.Close()
}

func TestNewInvalidTLSConfigReturnsError(t *testing.T) {
	_, err := New(Options{
		Host: config.HostConfig{
			Name:    "prod",
			URL:     "tcp://10.0.0.5:2376",
			TLS:     true,
			TLSCA:   "/nonexistent/ca.pem",
			TLSCert: "/nonexistent/cert.pem",
			TLSKey:  "/nonexistent/key.pem",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prod")
}

func newTestClient(t *testing.T, srv *httptest.Server) Client {
	t.Helper()
	cli, err := New(Options{
		Host: config.HostConfig{
			Name: "test",
			URL:  srv.URL,
		},
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestContainerLifecycleWithHTTPTest(t *testing.T) {
	var (
		started   bool
		stopQuery string
		restQuery string
		remForce  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/c1/start") && r.Method == http.MethodPost:
			started = true
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/containers/c1/stop") && r.Method == http.MethodPost:
			stopQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/containers/c1/restart") && r.Method == http.MethodPost:
			restQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/containers/c1") && r.Method == http.MethodDelete:
			remForce = r.URL.Query().Get("force")
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	ctx := context.Background()

	require.NoError(t, cli.ContainerStart(ctx, "c1"))
	assert.True(t, started)

	timeout := 15
	require.NoError(t, cli.ContainerStop(ctx, "c1", &timeout))
	assert.Contains(t, stopQuery, "t=15")

	require.NoError(t, cli.ContainerRestart(ctx, "c1", &timeout))
	assert.Contains(t, restQuery, "t=15")

	require.NoError(t, cli.ContainerRemove(ctx, "c1", true))
	assert.Equal(t, "1", remForce)
}

func TestContainerInspectWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/abcdef1234567890/json") && r.Method == http.MethodGet:
			resp := container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{
					ID:           "abcdef1234567890",
					Name:         "/api-server",
					Created:      "2026-11-28T09:00:00Z",
					RestartCount: 2,
					Platform:     "linux",
					Image:        "sha256:deadbeef",
					State: &container.State{
						Status:    "running",
						Running:   true,
						StartedAt: "2026-11-28T09:01:00Z",
						Health:    &container.Health{Status: "healthy"},
					},
				},
				Config: &container.Config{
					Image:      "myapp:1.2.3",
					Cmd:        []string{"./server", "--port=8080"},
					Entrypoint: []string{"/entrypoint.sh"},
					WorkingDir: "/app",
					Tty:        true,
					Env:        []string{"ENV=prod", "PORT=8080"},
					Labels:     map[string]string{"app": "api"},
				},
				Mounts: []container.MountPoint{
					{
						Type:        mount.TypeBind,
						Source:      "/host/data",
						Destination: "/data",
						Mode:        "rw",
						RW:          true,
					},
				},
				NetworkSettings: &container.NetworkSettings{
					NetworkSettingsBase: container.NetworkSettingsBase{
						Ports: nat.PortMap{
							nat.Port("8080/tcp"): []nat.PortBinding{
								{HostIP: "127.0.0.1", HostPort: "18080"},
							},
						},
					},
					Networks: map[string]*network.EndpointSettings{
						"z-net": {IPAddress: "172.20.0.5"},
						"a-net": {IPAddress: ""},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	detail, err := cli.ContainerInspect(context.Background(), "abcdef1234567890")
	require.NoError(t, err)

	assert.Equal(t, "abcdef1234567890", detail.ID)
	assert.Equal(t, "abcdef123456", detail.ShortID)
	assert.Equal(t, "api-server", detail.Name)
	assert.Equal(t, "myapp:1.2.3", detail.Image)
	assert.Equal(t, "running", detail.State)
	assert.True(t, strings.HasPrefix(detail.Status, "up (healthy) "),
		"status should report uptime alongside health, got %q", detail.Status)
	assert.Equal(t, "2026-11-28T09:00:00Z", detail.Created)
	assert.Equal(t, "2026-11-28T09:01:00Z", detail.StartedAt)
	assert.Equal(t, 2, detail.RestartCount)
	assert.Equal(t, "linux", detail.Platform)
	assert.Equal(t, "./server --port=8080", detail.Command)
	assert.Equal(t, "/entrypoint.sh", detail.Entrypoint)
	assert.Equal(t, "/app", detail.WorkingDir)
	assert.True(t, detail.TTY)
	assert.Equal(t, []string{"ENV=prod", "PORT=8080"}, detail.Env)
	assert.Equal(t, map[string]string{"app": "api"}, detail.Labels)
	assert.Equal(t, "172.20.0.5", detail.IPAddress)
	assert.Equal(t, []string{"a-net", "z-net"}, detail.Networks)
	require.Len(t, detail.Ports, 1)
	assert.Equal(t, PortBinding{IP: "127.0.0.1", PrivatePort: 8080, PublicPort: 18080, Type: "tcp"}, detail.Ports[0])
	require.Len(t, detail.Mounts, 1)
	assert.Equal(t, MountInfo{Type: "bind", Source: "/host/data", Destination: "/data", Mode: "rw", RW: true}, detail.Mounts[0])
}

func TestContainerLogsWithHTTPTest(t *testing.T) {
	var seenQuery string
	var ttyPayload = []byte("raw tty output\r\n")

	var muxPayload bytes.Buffer
	wOut := stdcopy.NewStdWriter(&muxPayload, stdcopy.Stdout)
	_, _ = wOut.Write([]byte("hello stdout\n"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/tty-c/json"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "tty-c"},
				Config:            &container.Config{Tty: true},
			})
		case strings.HasSuffix(r.URL.Path, "/containers/mux-c/json"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "mux-c"},
				Config:            &container.Config{Tty: false},
			})
		case strings.HasSuffix(r.URL.Path, "/containers/tty-c/logs"):
			seenQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(ttyPayload)
		case strings.HasSuffix(r.URL.Path, "/containers/mux-c/logs"):
			seenQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(muxPayload.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	ctx := context.Background()

	// Empty Tail defaults to "200", TTY container returns isTTY=true
	rc, isTTY, err := cli.ContainerLogs(ctx, "tty-c", LogOptions{Follow: true, Timestamps: true})
	require.NoError(t, err)
	assert.True(t, isTTY)
	assert.Contains(t, seenQuery, "tail=200")
	assert.Contains(t, seenQuery, "follow=1")
	assert.Contains(t, seenQuery, "timestamps=1")
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, ttyPayload, got)

	// Explicit Tail preserved, non-TTY container returns isTTY=false
	rc2, isTTY2, err := cli.ContainerLogs(ctx, "mux-c", LogOptions{Tail: "50"})
	require.NoError(t, err)
	assert.False(t, isTTY2)
	assert.Contains(t, seenQuery, "tail=50")
	got2, err := io.ReadAll(rc2)
	require.NoError(t, err)
	require.NoError(t, rc2.Close())
	assert.Equal(t, muxPayload.Bytes(), got2)
}

func TestContainerStatsWithHTTPTest(t *testing.T) {
	var seenStream string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/c1/stats"):
			seenStream = r.URL.Query().Get("stream")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(container.StatsResponse{
				ID:   "c1",
				Name: "/c1",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	rc, err := cli.ContainerStats(context.Background(), "c1", false)
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	assert.Equal(t, "0", seenStream)

	var decoded container.StatsResponse
	require.NoError(t, json.NewDecoder(rc).Decode(&decoded))
	assert.Equal(t, "c1", decoded.ID)
}

func TestIsNotFoundWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/missing/json"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container: missing"}`))
		case strings.HasSuffix(r.URL.Path, "/containers/boom/json"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"internal failure"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	ctx := context.Background()

	assert.False(t, IsNotFound(nil))
	assert.False(t, IsNotFound(errors.New("generic error")))

	_, errMissing := cli.ContainerInspect(ctx, "missing")
	require.Error(t, errMissing)
	assert.True(t, IsNotFound(errMissing))

	_, errBoom := cli.ContainerInspect(ctx, "boom")
	require.Error(t, errBoom)
	assert.False(t, IsNotFound(errBoom))
}
