package dockerx

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// buildServer serves a chunked JSON build stream from frames, flushing each
// frame so the client can decode incrementally. blockOnDone keeps the response
// open until the client disconnects; recordQuery captures the /build query.
func buildServer(t *testing.T, frames []string, gap time.Duration, blockOnDone bool, recordQuery func(string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/build") {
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
			<-r.Context().Done()
		}
	}))
}

func collectBuild(t *testing.T, ch <-chan BuildProgress, timeout time.Duration) []BuildProgress {
	t.Helper()
	var events []BuildProgress
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-deadline:
			t.Fatalf("timed out after %s waiting for build events (got %d)", timeout, len(events))
		}
	}
}

func TestImageBuildStreamWithHTTPTest(t *testing.T) {
	frames := []string{
		`{"status":"Step 1/2 : FROM alpine","id":"base"}` + "\n",
		`{"status":"Downloading","progressDetail":{"current":10,"total":100},"id":"layer1"}` + "\n",
		`{"status":"Downloading","progressDetail":{"current":40,"total":100},"id":"layer1"}` + "\n",
		`{"stream":"Step 2/2 : RUN echo hi\n"}` + "\n",
	}

	queries := make(chan string, 1)
	srv := buildServer(t, frames, 0, false, func(q string) { queries <- q })
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImageBuild(context.Background(), strings.NewReader("fake-tar"), ImageBuildOptions{
		Tags:       []string{"myapp:latest"},
		Dockerfile: "Dockerfile",
		NoCache:    true,
		PullParent: true,
		Labels:     map[string]string{"built": "dockertui"},
		BuildArgs:  map[string]string{"VERSION": "1.0"},
	})
	require.NoError(t, err)
	defer cancel()

	events := collectBuild(t, ch, 5*time.Second)
	require.NotEmpty(t, events)

	// Verify the query carries the options through the SDK.
	var seenQuery string
	select {
	case seenQuery = <-queries:
	case <-time.After(time.Second):
		t.Fatal("server never received the build request")
	}
	values, err := url.ParseQuery(seenQuery)
	require.NoError(t, err)
	assert.Contains(t, values["t"], "myapp:latest")
	assert.Equal(t, "Dockerfile", values.Get("dockerfile"))
	assert.Equal(t, "1", values.Get("nocache"))
	assert.Equal(t, "1", values.Get("pull"))
	assert.Contains(t, values.Get("buildargs"), "1.0")
	assert.Contains(t, values.Get("labels"), "dockertui")

	assert.Equal(t, "Step 1/2 : FROM alpine", events[0].Status)
	assert.Equal(t, "base", events[0].ID)
	require.NoError(t, events[0].Err)

	assert.Equal(t, "Downloading", events[1].Status)
	assert.Equal(t, int64(10), events[1].Current)
	assert.Equal(t, int64(100), events[1].Total)

	terminal := events[len(events)-1]
	assert.True(t, terminal.Done, "stream must terminate with a Done event, got %+v", terminal)
	assert.Equal(t, buildStatusComplete, terminal.Status)
	require.NoError(t, terminal.Err)

	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel must be closed after the terminal event")
	case <-time.After(2 * time.Second):
		t.Fatal("build channel was not closed after the stream completed")
	}
}

func TestImageBuildInStreamError(t *testing.T) {
	frames := []string{
		`{"status":"Step 1/1 : FROM alpine"}` + "\n",
		`{"errorDetail":{"message":"COPY failed: file not found"},"error":"COPY failed: file not found"}` + "\n",
	}

	srv := buildServer(t, frames, 0, false, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImageBuild(context.Background(), strings.NewReader("fake-tar"), ImageBuildOptions{Tags: []string{"myapp:1"}})
	require.NoError(t, err)
	defer cancel()

	events := collectBuild(t, ch, 5*time.Second)
	require.NotEmpty(t, events)

	var gotErr error
	for _, ev := range events {
		if ev.Err != nil {
			gotErr = ev.Err
		}
		assert.False(t, ev.Done, "an errored build must not emit a Done event")
	}
	require.Error(t, gotErr, "in-stream errorDetail must be surfaced, got events %+v", events)
	assert.Contains(t, gotErr.Error(), "COPY failed")
	assert.Contains(t, gotErr.Error(), "build image myapp:1")

	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel must be closed after an in-stream error")
	case <-time.After(2 * time.Second):
		t.Fatal("build channel was not closed after the in-stream error")
	}
}

func TestImageBuildLegacyErrorField(t *testing.T) {
	frames := []string{`{"error":"legacy build failure"}` + "\n"}

	srv := buildServer(t, frames, 0, false, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImageBuild(context.Background(), strings.NewReader("fake-tar"), ImageBuildOptions{})
	require.NoError(t, err)
	defer cancel()

	events := collectBuild(t, ch, 5*time.Second)
	require.Len(t, events, 1)
	require.Error(t, events[0].Err)
	assert.Contains(t, events[0].Err.Error(), "legacy build failure")
}

func TestImageBuildCancellation(t *testing.T) {
	// The server sends one frame then keeps the connection open until the client
	// disconnects; cancelling must close the channel promptly.
	srv := buildServer(t, []string{
		`{"status":"Downloading","progressDetail":{"current":1,"total":100},"id":"l1"}` + "\n",
	}, 0, true, nil)
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImageBuild(context.Background(), strings.NewReader("fake-tar"), ImageBuildOptions{Tags: []string{"slow:1"}})
	require.NoError(t, err)

	select {
	case ev, ok := <-ch:
		require.True(t, ok, "channel closed before the first event")
		assert.Equal(t, "Downloading", ev.Status)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first build event")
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
		t.Fatal("build channel did not close within 2s after cancel (possible goroutine leak)")
	}
}

func TestImageBuildNon200Response(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"build denied"}`))
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	ch, cancel, err := cli.ImageBuild(context.Background(), strings.NewReader("fake-tar"), ImageBuildOptions{})
	require.Error(t, err)
	assert.Nil(t, ch)
	assert.Nil(t, cancel)
	assert.Contains(t, err.Error(), "build image")
	assert.Contains(t, err.Error(), srv.URL)
}

func TestImageBuildCloseBodyOnCancel(t *testing.T) {
	// Exercise runImageBuild directly with a reader whose Read blocks until the
	// body is closed, mirroring a real network body. Closing must be triggered by
	// cancellation so the decoder goroutine exits promptly.
	unblock := make(chan struct{})
	var closed atomic.Bool
	rc := &trackedReadCloser{
		Reader: &cancelReader{unblock: unblock},
		closeFn: func() error {
			if closed.CompareAndSwap(false, true) {
				close(unblock)
			}
			return nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan BuildProgress, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runImageBuild(ctx, cancel, "test://daemon", []string{"app:1"}, rc, ch)
	}()

	// Give the decoder goroutine a chance to block on Read.
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runImageBuild did not return after cancellation")
	}
	assert.True(t, closed.Load(), "body must be closed on cancellation")

	// Channel must be closed by the goroutine.
	select {
	case _, ok := <-ch:
		assert.False(t, ok)
	case <-time.After(time.Second):
		t.Fatal("channel was not closed")
	}
}

type trackedReadCloser struct {
	io.Reader
	closeFn func() error
}

func (t *trackedReadCloser) Close() error {
	if t.closeFn != nil {
		return t.closeFn()
	}
	return nil
}

type cancelReader struct {
	unblock chan struct{}
}

func (c *cancelReader) Read([]byte) (int, error) {
	<-c.unblock
	return 0, io.ErrClosedPipe
}
