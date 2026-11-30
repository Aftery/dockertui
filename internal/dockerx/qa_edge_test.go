package dockerx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aftery/dockertui/internal/config"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorWrappingContainsEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container: nope"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		}
	}))
	defer srv.Close()

	host := config.HostConfig{Name: "test", URL: srv.URL}
	cli, err := New(Options{Host: host, HTTPClient: srv.Client()})
	require.NoError(t, err)
	defer cli.Close()

	ctx := context.Background()
	_, inspectErr := cli.ContainerInspect(ctx, "nope")
	require.Error(t, inspectErr)
	assert.Contains(t, inspectErr.Error(), srv.URL, "inspect error must mention endpoint")

	_, listErr := cli.ListContainers(ctx, true)
	require.Error(t, listErr)
	assert.Contains(t, listErr.Error(), srv.URL)

	_, _, logsErr := cli.ContainerLogs(ctx, "nope", LogOptions{})
	require.Error(t, logsErr)
	assert.Contains(t, logsErr.Error(), srv.URL)

	pingErr := cli.Ping(ctx)
	assert.NoError(t, pingErr)
}

func TestContainerLogsTailDefaultAndExplicit(t *testing.T) {
	var seenTail []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "c"},
			})
		case strings.HasSuffix(r.URL.Path, "/logs"):
			seenTail = append(seenTail, r.URL.Query().Get("tail"))
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli, err := New(Options{Host: config.HostConfig{Name: "test", URL: srv.URL}, HTTPClient: srv.Client()})
	require.NoError(t, err)
	defer cli.Close()

	ctx := context.Background()
	rc, _, err := cli.ContainerLogs(ctx, "c", LogOptions{})
	require.NoError(t, err)
	_ = rc.Close()
	rc, _, err = cli.ContainerLogs(ctx, "c", LogOptions{Tail: "all"})
	require.NoError(t, err)
	_ = rc.Close()

	require.Len(t, seenTail, 2)
	assert.Equal(t, "200", seenTail[0], "empty Tail must default to 200")
	assert.Equal(t, "all", seenTail[1])
}
