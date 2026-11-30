package dockerx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// volumeListPayload includes one volume with UsageData, one without (the common
// case outside /system/df), and one with explicit -1 sentinels.
const volumeListPayload = `{
  "Volumes": [
    {
      "Name": "zzz-data",
      "Driver": "local",
      "Mountpoint": "/var/lib/docker/volumes/zzz-data/_data",
      "Scope": "local",
      "CreatedAt": "2026-11-28T09:00:00Z",
      "Labels": {"com.example.owner": "team-a"},
      "UsageData": {"Size": 2048, "RefCount": 3}
    },
    {
      "Name": "aaa-cache",
      "Driver": "local",
      "Mountpoint": "/var/lib/docker/volumes/aaa-cache/_data",
      "Scope": "local",
      "CreatedAt": "2026-11-28T08:00:00Z",
      "Labels": null
    },
    {
      "Name": "mmm-nfs",
      "Driver": "nfs",
      "Mountpoint": "/mnt/nfs",
      "Scope": "global",
      "CreatedAt": "2026-11-28T07:00:00Z",
      "UsageData": {"Size": -1, "RefCount": -1}
    }
  ],
  "Warnings": ["driver nfs returned partial data"]
}`

func TestListVolumesWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/volumes") && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(volumeListPayload))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	vols, err := cli.ListVolumes(context.Background())
	require.NoError(t, err)
	require.Len(t, vols, 3)

	// Sorted by name ascending. Warnings must not fail the call.
	assert.Equal(t, "aaa-cache", vols[0].Name)
	assert.Equal(t, "local", vols[0].Driver)
	assert.Equal(t, "/var/lib/docker/volumes/aaa-cache/_data", vols[0].Mountpoint)
	assert.Equal(t, "2026-11-28T08:00:00Z", vols[0].CreatedAt)
	assert.Equal(t, int64(-1), vols[0].SizeBytes, "missing UsageData must map to -1")
	assert.Equal(t, int64(-1), vols[0].RefCount, "missing UsageData must map to -1")
	assert.Empty(t, vols[0].Labels)

	assert.Equal(t, "mmm-nfs", vols[1].Name)
	assert.Equal(t, "nfs", vols[1].Driver)
	assert.Equal(t, "global", vols[1].Scope)
	assert.Equal(t, int64(-1), vols[1].SizeBytes)
	assert.Equal(t, int64(-1), vols[1].RefCount)

	assert.Equal(t, "zzz-data", vols[2].Name)
	assert.Equal(t, int64(2048), vols[2].SizeBytes)
	assert.Equal(t, int64(3), vols[2].RefCount)
	assert.Equal(t, map[string]string{"com.example.owner": "team-a"}, vols[2].Labels)
}

func TestListVolumesHandlesNullVolumeEntry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Volumes":[null,{"Name":"only","Driver":"local"}]}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	vols, err := cli.ListVolumes(context.Background())
	require.NoError(t, err)
	require.Len(t, vols, 1, "nil volume entries must be skipped, not panic")
	assert.Equal(t, "only", vols[0].Name)
	assert.Equal(t, int64(-1), vols[0].SizeBytes)
}

func TestListVolumesErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.ListVolumes(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list volumes")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestVolumeRemoveForceFlag(t *testing.T) {
	var gotForce, gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.Contains(r.URL.Path, "/volumes/"):
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotForce = r.URL.Query().Get("force")
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	require.NoError(t, cli.VolumeRemove(context.Background(), "vol1", true))
	assert.Equal(t, http.MethodDelete, gotMethod)
	assert.Contains(t, gotPath, "/volumes/vol1")
	assert.Equal(t, "1", gotForce, "force must be forwarded")

	gotForce = ""
	require.NoError(t, cli.VolumeRemove(context.Background(), "vol1", false))
	assert.Empty(t, gotForce, "force=false must not set the query parameter")
}

func TestVolumeRemoveNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"get ghost: no such volume"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	err := cli.VolumeRemove(context.Background(), "ghost", false)
	require.Error(t, err)
	assert.True(t, IsNotFound(err), "404 must map to IsNotFound, got %v", err)
	assert.Contains(t, err.Error(), "remove volume ghost")
}

func TestVolumePruneWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/volumes/prune"):
			assert.Equal(t, http.MethodPost, r.Method)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"VolumesDeleted":["v1","v2"],"SpaceReclaimed":8192}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.VolumePrune(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, report.ItemsDeleted)
	assert.Equal(t, uint64(8192), report.SpaceReclaimed)
}

func TestShortIDHelper(t *testing.T) {
	assert.Equal(t, "abcdef123456", shortID("sha256:abcdef1234567890abcdef"))
	assert.Equal(t, "abcdef123456", shortID("abcdef1234567890abcdef"))
	assert.Equal(t, "short", shortID("short"))
	assert.Equal(t, "", shortID(""))
	// Container IDs must keep the existing truncateID behaviour.
	assert.Equal(t, truncateID("0123456789abcdef"), shortID("0123456789abcdef"))
}
