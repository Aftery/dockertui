package dockerx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetworkCreateWithHTTPTest(t *testing.T) {
	var (
		gotCreateMethod string
		gotCreatePath   string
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
		case strings.HasSuffix(r.URL.Path, "/networks/create"):
			gotCreateMethod = r.Method
			gotCreatePath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotCreateBody)
			_, _ = w.Write([]byte(`{"Id":"eeeeeeeeeeeeffffffffffff","Warning":""}`))
		case strings.Contains(r.URL.Path, "/networks/") && r.Method == http.MethodGet:
			gotInspectPath = r.URL.Path
			_, _ = w.Write([]byte(`{
			  "Name":"my-net",
			  "Id":"eeeeeeeeeeeeffffffffffff",
			  "Scope":"local",
			  "Driver":"bridge",
			  "Internal":true,
			  "Attachable":false,
			  "Containers":{"c1":{}}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	net, err := cli.NetworkCreate(context.Background(), "my-net", "bridge", true, map[string]string{"app": "dockertui"})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, gotCreateMethod)
	assert.True(t, strings.HasSuffix(gotCreatePath, "/networks/create"), "unexpected create path %q", gotCreatePath)
	assert.Equal(t, "my-net", gotCreateBody["Name"])
	assert.Equal(t, "bridge", gotCreateBody["Driver"])
	assert.Equal(t, true, gotCreateBody["Internal"])
	labels, ok := gotCreateBody["Labels"].(map[string]any)
	require.True(t, ok, "Labels must be forwarded in the create body")
	assert.Equal(t, "dockertui", labels["app"])

	// The summary is completed via inspect so Containers is populated.
	assert.Contains(t, gotInspectPath, "/networks/eeeeeeeeeeeeffffffffffff")
	assert.Equal(t, "eeeeeeeeeeee", net.ShortID)
	assert.Equal(t, "my-net", net.Name)
	assert.Equal(t, "bridge", net.Driver)
	assert.Equal(t, "local", net.Scope)
	assert.True(t, net.Internal)
	assert.False(t, net.Attachable)
	assert.Equal(t, 1, net.Containers)
}

func TestNetworkCreateErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":"network with name my-net already exists"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.NetworkCreate(context.Background(), "my-net", "bridge", false, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create network my-net")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestNetworkCreateInspectFailureFallsBackToIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/networks/create"):
			_, _ = w.Write([]byte(`{"Id":"deadbeefdeadbeef","Warning":""}`))
		default:
			// Inspect fails (e.g. network disappeared immediately).
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such network: deadbeefdeadbeef"}`))
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	net, err := cli.NetworkCreate(context.Background(), "ephemeral", "overlay", true, nil)
	require.NoError(t, err)
	assert.Equal(t, "deadbeefdead", net.ShortID)
	assert.Equal(t, "ephemeral", net.Name)
	assert.Equal(t, "overlay", net.Driver)
	assert.True(t, net.Internal)
	assert.Equal(t, -1, net.Containers, "inspect failure must report unknown count, not zero")
}

func TestVolumeCreateWithHTTPTest(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/volumes/create"):
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_, _ = w.Write([]byte(`{
			  "Name":"data",
			  "Driver":"local",
			  "Mountpoint":"/var/lib/docker/volumes/data/_data",
			  "Scope":"local",
			  "CreatedAt":"2026-11-29T10:00:00Z",
			  "Labels":{"app":"dockertui"}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	vol, err := cli.VolumeCreate(context.Background(), "data", "local", map[string]string{"app": "dockertui"})
	require.NoError(t, err)

	assert.Equal(t, "data", gotBody["Name"])
	assert.Equal(t, "local", gotBody["Driver"])
	labels, ok := gotBody["Labels"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "dockertui", labels["app"])

	assert.Equal(t, "data", vol.Name)
	assert.Equal(t, "local", vol.Driver)
	assert.Equal(t, "/var/lib/docker/volumes/data/_data", vol.Mountpoint)
	assert.Equal(t, "local", vol.Scope)
	assert.Equal(t, "2026-11-29T10:00:00Z", vol.CreatedAt)
	assert.Equal(t, int64(-1), vol.SizeBytes, "create response has no UsageData")
	assert.Equal(t, int64(-1), vol.RefCount)
	assert.Equal(t, map[string]string{"app": "dockertui"}, vol.Labels)
}

func TestVolumeCreateErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"driver not found"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.VolumeCreate(context.Background(), "data", "nope", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create volume data")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestImageTagWithHTTPTest(t *testing.T) {
	var (
		gotPath string
		gotRepo string
		gotTag  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.Contains(r.URL.Path, "/tag") && r.Method == http.MethodPost:
			gotPath = r.URL.Path
			gotRepo = r.URL.Query().Get("repo")
			gotTag = r.URL.Query().Get("tag")
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	require.NoError(t, cli.ImageTag(context.Background(), "redis:latest", "myrepo/redis:prod"))
	assert.Contains(t, gotPath, "/images/redis:latest/tag")
	assert.Contains(t, gotRepo, "myrepo/redis")
	assert.Equal(t, "prod", gotTag)
}

func TestImageTagErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such image: ghost:latest"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	err := cli.ImageTag(context.Background(), "ghost:latest", "other:1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tag image ghost:latest as other:1")
	assert.Contains(t, err.Error(), srv.URL)
}
