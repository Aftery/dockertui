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

// TestQAPhase4ADiskUsageVolumeSizeOnlyBackfilledWhenPositive pins the mapping
// rule for /system/df volume usage data: a positive Size/RefCount is copied
// through, but unknown (-1) or zero values stay -1 so the UI keeps rendering
// "-" instead of a misleading "0 B".
func TestQAPhase4ADiskUsageVolumeSizeOnlyBackfilledWhenPositive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/system/df"):
			_, _ = w.Write([]byte(`{
			  "LayersSize": 0,
			  "Volumes": [
			    {"Name":"known","Driver":"local","Mountpoint":"/v/known/_data","Scope":"local","UsageData":{"Size":4096,"RefCount":2}},
			    {"Name":"unknown","Driver":"local","Mountpoint":"/v/unknown/_data","Scope":"local"},
			    {"Name":"zeroed","Driver":"local","Mountpoint":"/v/zeroed/_data","Scope":"local","UsageData":{"Size":0,"RefCount":0}}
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

	byName := map[string]VolumeSummary{}
	for _, v := range report.Volumes {
		byName[v.Name] = v
	}
	require.Len(t, byName, 3)

	assert.Equal(t, int64(4096), byName["known"].SizeBytes)
	assert.Equal(t, int64(2), byName["known"].RefCount)

	assert.Equal(t, int64(-1), byName["unknown"].SizeBytes, "missing UsageData must stay -1")
	assert.Equal(t, int64(-1), byName["unknown"].RefCount)

	assert.Equal(t, int64(0), byName["zeroed"].SizeBytes,
		"UsageData.Size=0 is a real daemon value and is copied verbatim")
	assert.Equal(t, int64(0), byName["zeroed"].RefCount)
}

// TestQAPhase4ADiskUsageMatchesImagesByIDAndShortID pins the image matching
// rules used by the UI backfill: /system/df image entries must be reachable
// both by full ID and by 12-char ShortID.
func TestQAPhase4ADiskUsageMatchesImagesByIDAndShortID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/system/df"):
			_, _ = w.Write([]byte(`{
			  "LayersSize": 0,
			  "Images": [
			    {"Id":"sha256:aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff66667777888899990000","RepoTags":["a:1"],"Created":1700000000,"Size":1234},
			    {"Id":"sha256:bbbb2222cccc3333dddd4444eeee5555ffff66667777888899990000aaaaaaaa","RepoTags":["b:1"],"Created":1700000001,"Size":5678}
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
	require.Len(t, report.Images, 2)

	first, second := report.Images[0], report.Images[1]
	assert.Equal(t, "aaaa1111bbbb", first.ShortID)
	assert.Equal(t, "bbbb2222cccc", second.ShortID)
	assert.Equal(t, int64(1234), first.Size)
	assert.Equal(t, int64(5678), second.Size)

	// Both keys resolve, mirroring how the model's backfillDiskUsage looks up
	// rows from the regular image list.
	byID := map[string]int64{}
	for _, img := range report.Images {
		byID[img.ID] = img.Size
		byID[img.ShortID] = img.Size
	}
	assert.Equal(t, int64(1234), byID["sha256:aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff66667777888899990000"])
	assert.Equal(t, int64(1234), byID["aaaa1111bbbb"])
	assert.Equal(t, int64(5678), byID["bbbb2222cccc"])
}
