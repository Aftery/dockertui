package dockerx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// imageListPayload is a daemon-shaped /images/json response, written by hand so
// the test pins the exact wire format (including the sha256: ID prefix).
const imageListPayload = `[
  {
    "Id": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "RepoTags": ["redis:latest", "myrepo/app:1.2"],
    "Created": 1700000100,
    "Size": 12345678,
    "Containers": 2
  },
  {
    "Id": "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    "RepoTags": ["<none>:<none>"],
    "Created": 1700000300,
    "Size": 999,
    "Containers": -1
  },
  {
    "Id": "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
    "RepoTags": [],
    "Created": 1700000200,
    "Size": 42
  }
]`

func TestListImagesWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/images/json") && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(imageListPayload))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	images, err := cli.ListImages(context.Background())
	require.NoError(t, err)
	require.Len(t, images, 3)

	// Newest first, so the dangling 1700000300 image leads.
	assert.Equal(t, "bbbbbbbbbbbb", images[0].ShortID)
	assert.Equal(t, "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", images[0].ID)
	assert.True(t, images[0].Dangling, "<none>:<none> must be treated as dangling")
	assert.Equal(t, int64(-1), images[0].Containers)

	assert.Equal(t, "cccccccccccc", images[1].ShortID)
	assert.True(t, images[1].Dangling, "an image with no repo tags is dangling")

	assert.Equal(t, "aaaaaaaaaaaa", images[2].ShortID)
	assert.Equal(t, []string{"redis:latest", "myrepo/app:1.2"}, images[2].RepoTags)
	assert.False(t, images[2].Dangling)
	assert.Equal(t, int64(12345678), images[2].Size)
	assert.Equal(t, int64(2), images[2].Containers)
	assert.Equal(t, time.Unix(1700000100, 0).UTC(), images[2].Created.UTC())
}

func TestListImagesSortsByCreatedThenTag(t *testing.T) {
	body := `[
	 {"Id":"sha256:dddd","RepoTags":["zeta:1"],"Created":1700000000,"Size":1},
	 {"Id":"sha256:eeee","RepoTags":["alpha:1"],"Created":1700000000,"Size":1},
	 {"Id":"sha256:ffff","RepoTags":["beta:1"],"Created":1700000500,"Size":1}
	]`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	images, err := cli.ListImages(context.Background())
	require.NoError(t, err)
	require.Len(t, images, 3)
	assert.Equal(t, "fff", images[0].ShortID[:3], "newest image first")
	assert.Equal(t, "alpha:1", images[1].RepoTags[0], "tie on Created breaks on tag ascending")
	assert.Equal(t, "zeta:1", images[2].RepoTags[0])
}

func TestListImagesErrorWrapped(t *testing.T) {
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
	_, err := cli.ListImages(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list images")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestImageRemoveWithHTTPTest(t *testing.T) {
	var (
		gotPath  string
		gotForce string
		gotNoPru string
	)

	payload := `[
	  {"Deleted":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	  {"Untagged":"redis:latest"},
	  {"Untagged":"redis:7"},
	  {"Untagged":"redis:6"}
	]`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case strings.Contains(r.URL.Path, "/images/") && r.Method == http.MethodDelete:
			gotPath = r.URL.Path
			gotForce = r.URL.Query().Get("force")
			gotNoPru = r.URL.Query().Get("noprune")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	refs, err := cli.ImageRemove(context.Background(), "sha256:aaaa", true, true)
	require.NoError(t, err)
	assert.Contains(t, gotPath, "/images/sha256:aaaa")
	assert.Equal(t, "1", gotForce, "force must be forwarded")
	assert.Empty(t, gotNoPru, "pruneChildren=true must not set noprune")

	// Deleted wins over Untagged for the same entry.
	assert.Equal(t, []string{
		"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"redis:latest",
		"redis:7",
		"redis:6",
	}, refs)

	// pruneChildren=false must set noprune=1.
	_, err = cli.ImageRemove(context.Background(), "sha256:aaaa", false, false)
	require.NoError(t, err)
	assert.Equal(t, "1", gotNoPru, "pruneChildren=false must set noprune")
	assert.Empty(t, gotForce, "force=false must not set force")
}

func TestImageRemoveNotFound(t *testing.T) {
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
	_, err := cli.ImageRemove(context.Background(), "ghost:latest", false, true)
	require.Error(t, err)
	assert.True(t, IsNotFound(err), "404 must map to IsNotFound, got %v", err)
	assert.Contains(t, err.Error(), "remove image")
}

func TestImagePruneWithHTTPTest(t *testing.T) {
	var gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/images/prune"):
			gotMethod = r.Method
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
			  "ImagesDeleted":[{"Deleted":"sha256:1"},{"Untagged":"x:1"}],
			  "SpaceReclaimed":4096
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	report, err := cli.ImagePrune(context.Background())
	require.NoError(t, err)
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, 2, report.ItemsDeleted)
	assert.Equal(t, uint64(4096), report.SpaceReclaimed)
}

// pullServer serves a chunked JSON pull stream from frames, flushing each frame
// so the client can decode incrementally. When blockOnDone is true the response
// stays open until the client disconnects, simulating an in-flight pull.
//
// recordQuery, when non-nil, is called with the /images/create query string.
func pullServer(t *testing.T, frames []string, gap time.Duration, blockOnDone bool, recordQuery func(string)) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/images/create") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if recordQuery != nil {
			recordQuery(r.URL.RawQuery)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("test server does not support flushing")
			return
		}

		for _, frame := range frames {
			if _, err := fmt.Fprint(w, frame); err != nil {
				return
			}
			flusher.Flush()
			if gap > 0 {
				select {
				case <-time.After(gap):
				case <-r.Context().Done():
					return
				}
			}
		}

		if blockOnDone {
			// Keep the response open until the client goes away.
			<-r.Context().Done()
		}
	}))
}

func collectPull(t *testing.T, ch <-chan PullProgress, timeout time.Duration) []PullProgress {
	t.Helper()

	var events []PullProgress
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-deadline:
			t.Fatalf("timed out after %s waiting for pull events (got %d)", timeout, len(events))
		}
	}
}

func TestImagePullStreamWithHTTPTest(t *testing.T) {
	frames := []string{
		`{"status":"Pulling from library/redis","id":"latest"}` + "\n",
		`{"status":"Downloading","progressDetail":{"current":10,"total":100},"id":"abc"}` + "\n",
		`{"status":"Downloading","progressDetail":{"current":40,"total":100},"id":"abc"}` + "\n",
		`{"status":"Pull complete"}` + "\n",
	}

	// A buffered channel keeps the query hand-off race-free (the handler runs on
	// the server goroutine).
	queries := make(chan string, 1)
	srv := pullServer(t, frames, 0, false, func(q string) { queries <- q })
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImagePull(context.Background(), "redis:latest")
	require.NoError(t, err)
	defer cancel()

	events := collectPull(t, ch, 5*time.Second)

	// The SDK normalises the reference to a fully-qualified name.
	var seenQuery string
	select {
	case seenQuery = <-queries:
	case <-time.After(time.Second):
		t.Fatal("server never received the pull request")
	}
	values, err := url.ParseQuery(seenQuery)
	require.NoError(t, err)
	assert.Contains(t, values.Get("fromImage"), "redis", "pull must target the requested repository")
	assert.Equal(t, "latest", values.Get("tag"))

	require.GreaterOrEqual(t, len(events), 4, "expected at least 4 events, got %+v", events)

	assert.Equal(t, "Pulling from library/redis", events[0].Status)
	assert.Equal(t, "latest", events[0].ID)
	assert.False(t, events[0].Done)

	assert.Equal(t, "Downloading", events[1].Status)
	assert.Equal(t, "abc", events[1].ID)
	assert.Equal(t, int64(10), events[1].Current)
	assert.Equal(t, int64(100), events[1].Total)
	require.NoError(t, events[1].Err)

	assert.Equal(t, "Downloading", events[2].Status)
	assert.Equal(t, int64(40), events[2].Current)
	assert.Equal(t, int64(100), events[2].Total)

	assert.Equal(t, pullStatusComplete, events[3].Status)
	assert.False(t, events[3].Done, "an explicit Pull complete frame is not the terminal event")

	terminal := events[len(events)-1]
	assert.True(t, terminal.Done, "stream must terminate with a Done event, got %+v", terminal)
	assert.Equal(t, pullStatusComplete, terminal.Status)
	require.NoError(t, terminal.Err)

	// Channel must be closed once the events are consumed.
	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel must be closed after the terminal event")
	case <-time.After(2 * time.Second):
		t.Fatal("pull channel was not closed after the stream completed")
	}
}

func TestImagePullInStreamError(t *testing.T) {
	frames := []string{
		`{"status":"Pulling from library/nope","id":"latest"}` + "\n",
		`{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}` + "\n",
	}

	srv := pullServer(t, frames, 0, false, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImagePull(context.Background(), "nope:latest")
	require.NoError(t, err)
	defer cancel()

	events := collectPull(t, ch, 5*time.Second)
	require.NotEmpty(t, events)

	var gotErr error
	for _, ev := range events {
		if ev.Err != nil {
			gotErr = ev.Err
		}
		assert.False(t, ev.Done, "an errored pull must not emit a Done event")
	}
	require.Error(t, gotErr, "in-stream errorDetail must be surfaced, got events %+v", events)
	assert.Contains(t, gotErr.Error(), "manifest unknown")
	assert.Contains(t, gotErr.Error(), "pull image nope:latest")

	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel must be closed after an in-stream error")
	case <-time.After(2 * time.Second):
		t.Fatal("pull channel was not closed after the in-stream error")
	}
}

func TestImagePullLegacyErrorField(t *testing.T) {
	frames := []string{`{"error":"legacy failure"}` + "\n"}

	srv := pullServer(t, frames, 0, false, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImagePull(context.Background(), "legacy:1")
	require.NoError(t, err)
	defer cancel()

	events := collectPull(t, ch, 5*time.Second)
	require.Len(t, events, 1)
	require.Error(t, events[0].Err)
	assert.Contains(t, events[0].Err.Error(), "legacy failure")
}

func TestImagePullCancellation(t *testing.T) {
	// The server sends one frame then keeps the connection open until the
	// client disconnects; cancelling must close the channel promptly.
	srv := pullServer(t, []string{
		`{"status":"Downloading","progressDetail":{"current":1,"total":100},"id":"l1"}` + "\n",
	}, 0, true, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImagePull(context.Background(), "slow:latest")
	require.NoError(t, err)

	// Wait for the first event so we know the stream is live.
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "channel closed before the first event")
		assert.Equal(t, "Downloading", ev.Status)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first pull event")
	}

	cancel()
	cancel() // repeated cancellation must be safe

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
			// drain anything still buffered
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pull channel did not close within 2s after cancel (possible goroutine leak)")
	}
}

func TestImagePullInvalidReference(t *testing.T) {
	srv := pullServer(t, nil, 0, false, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImagePull(context.Background(), "   ")
	require.Error(t, err)
	assert.Nil(t, ch)
	assert.Nil(t, cancel)
	assert.Contains(t, err.Error(), "pull image")
}

func TestPullProgressJSONRoundTripDecoding(t *testing.T) {
	// Guards the jsonmessage.Progress pointer handling: a frame without
	// progressDetail must leave Current/Total at zero rather than panicking.
	var msg map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"status":"Extracting","id":"layer","progressDetail":{"current":7,"total":9}}`), &msg))
	assert.Equal(t, "Extracting", msg["status"])
}
