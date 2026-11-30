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

// TestQAPhase4ASystemPruneAllFailuresAreIndependent drives every prune endpoint
// with a 500 and asserts that the five failures never overwrite each other:
// Errs must hold all five keys, counts stay zero and SpaceReclaimed is not
// polluted by partial writes.
func TestQAPhase4ASystemPruneAllFailuresAreIndependent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/prune"),
			strings.HasSuffix(r.URL.Path, "/images/prune"),
			strings.HasSuffix(r.URL.Path, "/networks/prune"),
			strings.HasSuffix(r.URL.Path, "/volumes/prune"),
			strings.HasSuffix(r.URL.Path, "/build/prune"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.SystemPrune(context.Background(), SystemPruneOptions{
		Containers: true,
		Images:     true,
		Networks:   true,
		Volumes:    true,
		BuildCache: true,
	})
	require.NoError(t, err, "a system prune with per-resource failures is not a top-level failure")

	// Every resource failed, and the aggregation preserved each failure under
	// its own key.
	for _, key := range []string{
		pruneKeyContainers, pruneKeyImages, pruneKeyNetworks, pruneKeyVolumes, pruneKeyBuildCache,
	} {
		require.Contains(t, report.Errs, key, "Errs must record the %q failure", key)
		assert.Contains(t, report.Errs[key].Error(), "boom")
		assert.NotContains(t, report.PerResource, key)
	}
	assert.Len(t, report.Errs, 5)
	assert.Equal(t, 0, report.ContainersDeleted)
	assert.Equal(t, 0, report.ImagesDeleted)
	assert.Equal(t, 0, report.NetworksDeleted)
	assert.Equal(t, 0, report.VolumesDeleted)
	assert.Equal(t, 0, report.BuildCacheDeleted)
	assert.Equal(t, uint64(0), report.SpaceReclaimed)
}

// TestQAPhase4ASystemPruneBuildCacheNilReport covers daemons that answer
// /build/prune with a JSON null body: the SDK decodes that into a nil report
// pointer and the aggregation must treat it as a zero-count success instead of
// panicking.
func TestQAPhase4ASystemPruneBuildCacheNilReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/build/prune"):
			_, _ = w.Write([]byte("null"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.SystemPrune(context.Background(), SystemPruneOptions{BuildCache: true})
	require.NoError(t, err)
	assert.Empty(t, report.Errs)
	assert.Equal(t, 0, report.BuildCacheDeleted)
	assert.Equal(t, uint64(0), report.SpaceReclaimed)
	pr := report.PerResource[pruneKeyBuildCache]
	assert.Equal(t, 0, pr.ItemsDeleted)
	assert.Equal(t, uint64(0), pr.SpaceReclaimed)
}
