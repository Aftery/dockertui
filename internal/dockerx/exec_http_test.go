package dockerx

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// execTestServer emulates the exec endpoints closely enough to exercise the real
// client: create returns an id, start hijacks the connection and streams a
// scripted payload, inspect reports the exit code. This covers the parts a unit
// stub cannot — hijack upgrade, TTY raw streaming, stdcopy demultiplexing.
type execTestServer struct {
	t *testing.T

	tty        bool
	payload    string // raw bytes for a TTY session
	stdout     string // multiplexed stdout for a non-TTY session
	stderr     string
	exitCode   int
	createErr  string // JSON error message for create
	inspectErr string

	createdOpts  []map[string]any
	inspectedIDs []string
	startedIDs   []string
	received     chan string // bytes the client wrote to the session
}

func newExecTestServer(t *testing.T) (*execTestServer, *httptest.Server) {
	t.Helper()
	es := &execTestServer{t: t, received: make(chan string, 8)}
	srv := httptest.NewServer(http.HandlerFunc(es.handle))
	t.Cleanup(srv.Close)
	return es, srv
}

// newHijackTestClient builds a client whose endpoint uses the tcp:// scheme.
// Hijacking dials the endpoint directly, so an http:// host (what httptest.URL
// returns) is rejected with "unknown network http" before any request is made.
func newHijackTestClient(t *testing.T, srv *httptest.Server) Client {
	t.Helper()
	host := "tcp://" + strings.TrimPrefix(srv.URL, "http://")
	cli, err := New(Options{
		Host:       config.HostConfig{Name: "exec-test", URL: host},
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func (es *execTestServer) handle(w http.ResponseWriter, r *http.Request) {
	// The client may prefix every path with /v1.xx; strip it so the route
	// matching below stays readable.
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1.") {
		if i := strings.Index(path[1:], "/"); i >= 0 {
			path = path[1+i:]
		}
	}
	switch {
	case strings.HasSuffix(path, "/_ping"):
		w.Header().Set("API-Version", "1.47")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))

	case strings.HasSuffix(path, "/exec") && strings.Contains(path, "/containers/"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		es.createdOpts = append(es.createdOpts, body)
		w.Header().Set("Content-Type", "application/json")
		if es.createErr != "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"` + es.createErr + `"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"exec-abc"}`))

	case strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/start"):
		es.startedIDs = append(es.startedIDs, strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/start"))
		es.hijackAndServe(w, r)

	case strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/resize"):
		w.WriteHeader(http.StatusOK)

	case strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/json"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/json")
		es.inspectedIDs = append(es.inspectedIDs, id)
		w.Header().Set("Content-Type", "application/json")
		if es.inspectErr != "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"` + es.inspectErr + `"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ID":          id,
			"Running":     false,
			"ExitCode":    es.exitCode,
			"ContainerID": "c1",
		})

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// hijackAndServe upgrades the connection and writes the scripted payload, then
// echoes whatever the client sends back on es.received.
func (es *execTestServer) hijackAndServe(w http.ResponseWriter, r *http.Request) {
	// Drain the start-request body BEFORE hijacking. It is sent after the
	// headers, so leaving it unread would make the first session read below
	// return the JSON body instead of the client's input.
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		es.t.Error("response writer does not support hijacking")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		es.t.Errorf("hijack: %v", err)
		return
	}
	defer func() { _ = conn.Close() }()

	contentType := "application/vnd.docker.raw-stream"
	if !es.tty {
		contentType = "application/vnd.docker.multiplexed-stream"
	}
	_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: " + contentType + "\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	_ = rw.Flush()

	if es.tty {
		_, _ = rw.WriteString(es.payload)
	} else {
		if es.stdout != "" {
			_, _ = stdcopy.NewStdWriter(rw, stdcopy.Stdout).Write([]byte(es.stdout))
		}
		if es.stderr != "" {
			_, _ = stdcopy.NewStdWriter(rw, stdcopy.Stderr).Write([]byte(es.stderr))
		}
	}
	_ = rw.Flush()

	// Capture one client write (input forwarding) before shutting down, with a
	// short deadline so a quiet session does not hang the test.
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	}
	buf := make([]byte, 256)
	if n, rerr := rw.Read(buf); n > 0 {
		select {
		case es.received <- string(buf[:n]):
		default:
		}
	} else if rerr != nil {
		return
	}
}

// TestExecTTYSessionStreamsAndCloses drives a TTY session end to end and asserts
// the raw payload reaches the caller and the session is closable.
func TestExecTTYSessionStreamsAndCloses(t *testing.T) {
	es, srv := newExecTestServer(t)
	es.tty = true
	es.payload = "root@abc:/# "
	es.exitCode = 0

	cli := newHijackTestClient(t, srv)
	session, stream, err := cli.Exec(context.Background(), "c1", ExecOptions{
		Cmd:  []string{"/bin/bash", "-i"},
		TTY:  true,
		Rows: 30,
		Cols: 100,
	})
	require.NoError(t, err)
	require.NotNil(t, session)
	require.NotNil(t, stream)

	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	assert.Equal(t, "root@abc:/# ", string(data), "a TTY session is a raw stream with no frame headers")

	require.Len(t, es.createdOpts, 1)
	assert.Equal(t, true, es.createdOpts[0]["Tty"])
	assert.Equal(t, true, es.createdOpts[0]["AttachStdin"])
	assert.Equal(t, []any{"/bin/bash", "-i"}, es.createdOpts[0]["Cmd"])
	assert.Equal(t, []any{float64(30), float64(100)}, es.createdOpts[0]["ConsoleSize"])
	assert.Equal(t, []string{"exec-abc"}, es.startedIDs, "attach is the start call")

	require.NoError(t, session.Close())
	assert.Equal(t, "exec-abc", session.ID())
}

// TestExecNonTTYDemultiplexesFrames: a non-TTY session must strip the 8-byte
// frame headers instead of leaking them into the terminal.
func TestExecNonTTYDemultiplexesFrames(t *testing.T) {
	es, srv := newExecTestServer(t)
	es.tty = false
	es.stdout = "ok\n"
	es.stderr = "warn\n"

	cli := newHijackTestClient(t, srv)
	session, stream, err := cli.Exec(context.Background(), "c1", ExecOptions{Cmd: []string{"sh", "-c", "true"}})
	require.NoError(t, err)
	defer func() { _ = session.Close() }()

	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	assert.Equal(t, "ok\nwarn\n", string(data))
	assert.NotContains(t, string(data), "\x01\x00\x00\x00", "frame headers must be stripped")
}

// TestExecSendsInputToSession: bytes written to the stream reach the daemon.
func TestExecSendsInputToSession(t *testing.T) {
	es, srv := newExecTestServer(t)
	es.tty = true
	es.payload = ""

	cli := newHijackTestClient(t, srv)
	session, stream, err := cli.Exec(context.Background(), "c1", ExecOptions{TTY: true})
	require.NoError(t, err)
	defer func() { _ = session.Close() }()

	_, err = stream.Write([]byte("echo hi\n"))
	require.NoError(t, err)

	select {
	case got := <-es.received:
		assert.Equal(t, "echo hi\n", got)
	case <-time.After(3 * time.Second):
		t.Fatal("the daemon never received the session input")
	}
}

// TestExecCreateErrorSurfaces: a daemon rejection must be reported, not ignored.
func TestExecCreateErrorSurfaces(t *testing.T) {
	es, srv := newExecTestServer(t)
	es.createErr = "container is not running"

	cli := newHijackTestClient(t, srv)
	_, _, err := cli.Exec(context.Background(), "c1", ExecOptions{TTY: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "container is not running")
}

// TestExecResizeReachesDaemon: resize posts the new console size.
func TestExecResizeReachesDaemon(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/resize"):
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/exec"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"exec-r"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newHijackTestClient(t, srv)
	session := &sdkExecSession{client: cli.(*sdkClient), execID: "exec-r"}
	require.NoError(t, session.Resize(42, 132))
	assert.Equal(t, "h=42&w=132", gotQuery)

	// A zero size is a no-op rather than an error.
	require.NoError(t, session.Resize(0, 0))
	assert.Equal(t, "h=42&w=132", gotQuery)
}

// TestExecCommandCapturesStreamsAndExitCode covers the one-shot path.
func TestExecCommandCapturesStreamsAndExitCode(t *testing.T) {
	es, srv := newExecTestServer(t)
	es.tty = false
	es.stdout = "hello\n"
	es.stderr = "boom\n"
	es.exitCode = 3

	cli := newHijackTestClient(t, srv)
	res, err := cli.ExecCommand(context.Background(), "c1", ExecOptions{Cmd: []string{"sh", "-c", "hello"}})
	require.NoError(t, err)
	assert.Equal(t, 3, res.ExitCode)
	assert.Equal(t, "hello\n", res.Stdout)
	assert.Equal(t, "boom\n", res.Stderr)
	assert.False(t, res.Truncated)
	assert.Equal(t, []string{"exec-abc"}, es.inspectedIDs, "the exit code comes from exec inspect")
}

// TestExecCommandTimeoutUnblocks: a cancelled context must not leave the caller
// blocked on the hijacked socket (that is the goroutine-leak path).
func TestExecCommandTimeoutUnblocks(t *testing.T) {
	var started atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/exec"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"exec-hang"}`))
		case strings.HasSuffix(r.URL.Path, "/start"):
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.multiplexed-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_, _ = stdcopy.NewStdWriter(rw, stdcopy.Stdout).Write([]byte("partial"))
			_ = rw.Flush()
			started.Store(true)
			// Hold the connection open: the client must give up on its own.
			time.Sleep(3 * time.Second)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newHijackTestClient(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := cli.ExecCommand(ctx, "c1", ExecOptions{Cmd: []string{"sleep", "99"}})
		done <- err
	}()

	select {
	case <-done:
		assert.True(t, started.Load(), "the hanging session must have been established first")
	case <-time.After(5 * time.Second):
		t.Fatal("ExecCommand did not return after its context expired: the read was not unblocked")
	}
}
