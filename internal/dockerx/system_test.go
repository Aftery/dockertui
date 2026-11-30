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

// systemPruneHandler returns a handler that serves all five prune endpoints with
// fixed, recognisable responses. When failVolumes is true the volumes prune
// endpoint returns 500 so partial-failure aggregation can be exercised.
func systemPruneHandler(t *testing.T, failVolumes bool) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ContainersDeleted": []string{"c1", "c2"},
				"SpaceReclaimed":    100,
			})
		case strings.HasSuffix(r.URL.Path, "/images/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ImagesDeleted":  []map[string]string{{"Deleted": "sha256:1"}, {"Untagged": "x:1"}},
				"SpaceReclaimed": 200,
			})
		case strings.HasSuffix(r.URL.Path, "/networks/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"NetworksDeleted": []string{"n1", "n2", "n3"},
			})
		case strings.HasSuffix(r.URL.Path, "/volumes/prune"):
			if failVolumes {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"volume in use"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"VolumesDeleted": []string{"v1"},
				"SpaceReclaimed": 300,
			})
		case strings.HasSuffix(r.URL.Path, "/build/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"CachesDeleted":  []string{"b1", "b2"},
				"SpaceReclaimed": 400,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestSystemPruneFullSuccess(t *testing.T) {
	srv := httptest.NewServer(systemPruneHandler(t, false))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.SystemPrune(context.Background(), SystemPruneOptions{
		Containers: true,
		Images:     true,
		Networks:   true,
		Volumes:    true,
		BuildCache: true,
	})
	require.NoError(t, err)

	assert.Equal(t, 2, report.ContainersDeleted)
	assert.Equal(t, 2, report.ImagesDeleted)
	assert.Equal(t, 3, report.NetworksDeleted)
	assert.Equal(t, 1, report.VolumesDeleted)
	assert.Equal(t, 2, report.BuildCacheDeleted)
	assert.Equal(t, uint64(100+200+300+400), report.SpaceReclaimed)
	assert.Empty(t, report.Errs)
	assert.Len(t, report.PerResource, 5)

	assert.Equal(t, PruneReport{ItemsDeleted: 2, SpaceReclaimed: 100}, report.PerResource[pruneKeyContainers])
	assert.Equal(t, PruneReport{ItemsDeleted: 2, SpaceReclaimed: 200}, report.PerResource[pruneKeyImages])
	assert.Equal(t, PruneReport{ItemsDeleted: 3}, report.PerResource[pruneKeyNetworks])
	assert.Equal(t, PruneReport{ItemsDeleted: 1, SpaceReclaimed: 300}, report.PerResource[pruneKeyVolumes])
	assert.Equal(t, PruneReport{ItemsDeleted: 2, SpaceReclaimed: 400}, report.PerResource[pruneKeyBuildCache])
}

func TestSystemPrunePartialFailure(t *testing.T) {
	srv := httptest.NewServer(systemPruneHandler(t, true))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.SystemPrune(context.Background(), SystemPruneOptions{
		Containers: true,
		Images:     true,
		Networks:   true,
		Volumes:    true,
		BuildCache: true,
	})
	require.NoError(t, err)

	// A volumes failure must not wipe the successful counts or reclaimed space.
	assert.Equal(t, 2, report.ContainersDeleted)
	assert.Equal(t, 2, report.ImagesDeleted)
	assert.Equal(t, 3, report.NetworksDeleted)
	assert.Equal(t, 0, report.VolumesDeleted)
	assert.Equal(t, 2, report.BuildCacheDeleted)
	assert.Equal(t, uint64(100+200+400), report.SpaceReclaimed)

	require.Len(t, report.Errs, 1)
	require.Contains(t, report.Errs, pruneKeyVolumes)
	assert.Contains(t, report.Errs[pruneKeyVolumes].Error(), "prune volumes")
	assert.Contains(t, report.Errs[pruneKeyVolumes].Error(), srv.URL)

	// The failing resource has no PerResource entry.
	assert.NotContains(t, report.PerResource, pruneKeyVolumes)
	assert.Len(t, report.PerResource, 4)
}

func TestSystemPruneEmptyOptionsReturnsZeros(t *testing.T) {
	srv := httptest.NewServer(systemPruneHandler(t, false))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.SystemPrune(context.Background(), SystemPruneOptions{})
	require.NoError(t, err)

	assert.Equal(t, SystemPruneReport{
		PerResource: map[string]PruneReport{},
		Errs:        map[string]error{},
	}, report)
}

func TestDiskUsageWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/system/df"):
			_, _ = w.Write([]byte(`{
			  "LayersSize": 12345,
			  "Images": [
			    {"Id":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","RepoTags":["redis:latest"],"Created":1700000100,"Size":111,"Containers":2}
			  ],
			  "Containers": [
			    {"Id":"cccccccccccccccc","Names":["/web"],"Image":"redis:latest","State":"running","Status":"Up 2 hours","Created":1700000200}
			  ],
			  "Volumes": [
			    {"Name":"with-usage","Driver":"local","Mountpoint":"/var/lib/docker/volumes/with-usage/_data","Scope":"local","CreatedAt":"2026-11-28T09:00:00Z","UsageData":{"Size":2048,"RefCount":3}},
			    {"Name":"without-usage","Driver":"local","Mountpoint":"/var/lib/docker/volumes/without-usage/_data","Scope":"local"}
			  ]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.DiskUsage(context.Background())
	require.NoError(t, err)

	assert.Equal(t, int64(12345), report.LayersSize)
	require.Len(t, report.Images, 1)
	assert.Equal(t, "aaaaaaaaaaaa", report.Images[0].ShortID)
	assert.Equal(t, int64(111), report.Images[0].Size)
	assert.Equal(t, int64(2), report.Images[0].Containers)

	require.Len(t, report.Containers, 1)
	assert.Equal(t, "web", report.Containers[0].Name)
	assert.Equal(t, "redis:latest", report.Containers[0].Image)

	// The /system/df endpoint is where volume UsageData lives; mapping it is the
	// Phase 4A fix.
	require.Len(t, report.Volumes, 2)
	assert.Equal(t, "with-usage", report.Volumes[0].Name)
	assert.Equal(t, int64(2048), report.Volumes[0].SizeBytes)
	assert.Equal(t, int64(3), report.Volumes[0].RefCount)

	assert.Equal(t, "without-usage", report.Volumes[1].Name)
	assert.Equal(t, int64(-1), report.Volumes[1].SizeBytes)
	assert.Equal(t, int64(-1), report.Volumes[1].RefCount)
}

func TestDiskUsageErrorWrapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.DiskUsage(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk usage")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestSystemPruneReportKeyConstants(t *testing.T) {
	// Pin the wire-facing keys so UI consumers can index Errs/PerResource stably.
	assert.Equal(t, "containers", pruneKeyContainers)
	assert.Equal(t, "images", pruneKeyImages)
	assert.Equal(t, "networks", pruneKeyNetworks)
	assert.Equal(t, "volumes", pruneKeyVolumes)
	assert.Equal(t, "buildcache", pruneKeyBuildCache)
}
