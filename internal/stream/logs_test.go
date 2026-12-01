package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/pprof"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDockerClient struct {
	eventsFn func(ctx context.Context) (<-chan dockerx.DockerEvent, <-chan error, error)
	logsFn   func(ctx context.Context, id string, opts dockerx.LogOptions) (io.ReadCloser, bool, error)
	statsFn  func(ctx context.Context, id string, stream bool) (io.ReadCloser, error)
}

func (f *fakeDockerClient) Events(ctx context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
	if f.eventsFn != nil {
		return f.eventsFn(ctx)
	}
	events := make(chan dockerx.DockerEvent)
	errs := make(chan error)
	close(events)
	close(errs)
	return events, errs, nil
}

func (f *fakeDockerClient) Ping(context.Context) error { return nil }
func (f *fakeDockerClient) ListContainers(context.Context, bool) ([]dockerx.ContainerSummary, error) {
	return nil, nil
}
func (f *fakeDockerClient) ContainerStart(context.Context, string) error { return nil }
func (f *fakeDockerClient) ContainerStop(context.Context, string, *int) error {
	return nil
}
func (f *fakeDockerClient) ContainerRestart(context.Context, string, *int) error {
	return nil
}
func (f *fakeDockerClient) ContainerRemove(context.Context, string, bool) error { return nil }
func (f *fakeDockerClient) ContainerInspect(context.Context, string) (dockerx.ContainerDetail, error) {
	return dockerx.ContainerDetail{}, nil
}
func (f *fakeDockerClient) ContainerCreate(context.Context, dockerx.ContainerCreateOptions) (dockerx.ContainerSummary, error) {
	return dockerx.ContainerSummary{}, nil
}
func (f *fakeDockerClient) ContainerLogs(ctx context.Context, id string, opts dockerx.LogOptions) (io.ReadCloser, bool, error) {
	return f.logsFn(ctx, id, opts)
}
func (f *fakeDockerClient) ContainerStats(ctx context.Context, id string, stream bool) (io.ReadCloser, error) {
	return f.statsFn(ctx, id, stream)
}

// Phase 2 surface: unimplemented here because the stream package only consumes
// the container log/stats endpoints.
func (f *fakeDockerClient) ListImages(context.Context) ([]dockerx.ImageSummary, error) {
	return nil, nil
}
func (f *fakeDockerClient) ImageRemove(context.Context, string, bool, bool) ([]string, error) {
	return nil, nil
}
func (f *fakeDockerClient) ImagePrune(context.Context) (dockerx.PruneReport, error) {
	return dockerx.PruneReport{}, nil
}
func (f *fakeDockerClient) ImagePull(context.Context, string) (<-chan dockerx.PullProgress, context.CancelFunc, error) {
	return nil, nil, nil
}
func (f *fakeDockerClient) ListNetworks(context.Context) ([]dockerx.NetworkSummary, error) {
	return nil, nil
}
func (f *fakeDockerClient) NetworkRemove(context.Context, string) error { return nil }
func (f *fakeDockerClient) NetworkPrune(context.Context) (dockerx.PruneReport, error) {
	return dockerx.PruneReport{}, nil
}
func (f *fakeDockerClient) ListVolumes(context.Context) ([]dockerx.VolumeSummary, error) {
	return nil, nil
}
func (f *fakeDockerClient) VolumeRemove(context.Context, string, bool) error { return nil }
func (f *fakeDockerClient) VolumePrune(context.Context) (dockerx.PruneReport, error) {
	return dockerx.PruneReport{}, nil
}

// Phase 4A no-ops required to satisfy dockerx.Client.
func (f *fakeDockerClient) SystemPrune(context.Context, dockerx.SystemPruneOptions) (dockerx.SystemPruneReport, error) {
	return dockerx.SystemPruneReport{}, nil
}

func (f *fakeDockerClient) NetworkCreate(context.Context, string, string, bool, map[string]string) (dockerx.NetworkSummary, error) {
	return dockerx.NetworkSummary{}, nil
}

func (f *fakeDockerClient) VolumeCreate(context.Context, string, string, map[string]string) (dockerx.VolumeSummary, error) {
	return dockerx.VolumeSummary{}, nil
}

func (f *fakeDockerClient) ImageBuild(context.Context, io.Reader, dockerx.ImageBuildOptions) (<-chan dockerx.BuildProgress, context.CancelFunc, error) {
	ch := make(chan dockerx.BuildProgress)
	close(ch)
	return ch, func() {}, nil
}

func (f *fakeDockerClient) ImageTag(context.Context, string, string) error { return nil }

func (f *fakeDockerClient) DiskUsage(context.Context) (dockerx.DiskUsageReport, error) {
	return dockerx.DiskUsageReport{}, nil
}

// Phase 4B no-ops required to satisfy dockerx.Client.
func (f *fakeDockerClient) Exec(context.Context, string, dockerx.ExecOptions) (dockerx.ExecSession, io.ReadWriteCloser, error) {
	return nil, nil, nil
}

func (f *fakeDockerClient) ExecCommand(context.Context, string, dockerx.ExecOptions) (dockerx.ExecResult, error) {
	return dockerx.ExecResult{}, nil
}

func (f *fakeDockerClient) Endpoint() string { return "fake://test" }
func (f *fakeDockerClient) Close() error     { return nil }

type trackedReadCloser struct {
	io.Reader
	closeFn func() error
	closed  atomic.Bool
}

func (t *trackedReadCloser) Close() error {
	t.closed.Store(true)
	if t.closeFn != nil {
		return t.closeFn()
	}
	return nil
}

func collectLogEvents(t *testing.T, ch <-chan LogEvent) ([]dockerx.LogLine, bool, error) {
	t.Helper()
	var (
		lines  []dockerx.LogLine
		sawEOF bool
		gotErr error
	)
	for ev := range ch {
		if len(ev.Lines) > 0 {
			lines = append(lines, ev.Lines...)
		}
		if ev.EOF {
			sawEOF = true
		}
		if ev.Err != nil {
			gotErr = ev.Err
		}
	}
	return lines, sawEOF, gotErr
}

func TestStartLogStreamMultiplexedNonTTY(t *testing.T) {
	var buf bytes.Buffer
	wOut := stdcopy.NewStdWriter(&buf, stdcopy.Stdout)
	wErr := stdcopy.NewStdWriter(&buf, stdcopy.Stderr)

	_, err := wOut.Write([]byte("2026-11-28T10:00:00.123Z stdout line 1\n"))
	require.NoError(t, err)
	_, err = wErr.Write([]byte("2026-11-28T10:00:01.000Z stderr bad:"))
	require.NoError(t, err)
	_, err = wErr.Write([]byte{0xff, '\n'})
	require.NoError(t, err)
	_, err = wOut.Write([]byte("2026-11-28T10:00:02.000Z stdout line 2"))
	require.NoError(t, err)

	cli := &fakeDockerClient{
		logsFn: func(_ context.Context, id string, opts dockerx.LogOptions) (io.ReadCloser, bool, error) {
			assert.Equal(t, "c1", id)
			return io.NopCloser(bytes.NewReader(buf.Bytes())), false, nil
		},
	}

	ch, cancel := StartLogStream(context.Background(), cli, "c1", dockerx.LogOptions{Timestamps: true})
	defer cancel()

	lines, sawEOF, gotErr := collectLogEvents(t, ch)
	require.NoError(t, gotErr)
	assert.True(t, sawEOF)
	require.Len(t, lines, 3)

	// Verify both stdout and stderr lines were demuxed without binary headers and sanitized.
	var gotOut, gotErrLines []dockerx.LogLine
	for _, l := range lines {
		switch l.Stream {
		case dockerx.StreamStdout:
			gotOut = append(gotOut, l)
		case dockerx.StreamStderr:
			gotErrLines = append(gotErrLines, l)
		default:
			t.Fatalf("unexpected stream kind %q", l.Stream)
		}
	}

	require.Len(t, gotOut, 2)
	assert.Equal(t, "stdout line 1", gotOut[0].Text)
	assert.Equal(t, 2026, gotOut[0].Timestamp.Year())
	assert.Equal(t, "stdout line 2", gotOut[1].Text)

	require.Len(t, gotErrLines, 1)
	assert.Equal(t, "stderr bad:?", gotErrLines[0].Text)
	assert.Equal(t, 2026, gotErrLines[0].Timestamp.Year())
}

func TestStartLogStreamTTYAndBatching(t *testing.T) {
	var raw bytes.Buffer
	const totalLines = 150
	for i := range totalLines {
		fmt.Fprintf(&raw, "2026-11-28T10:00:00Z tty line %d\r\n", i)
	}

	cli := &fakeDockerClient{
		logsFn: func(context.Context, string, dockerx.LogOptions) (io.ReadCloser, bool, error) {
			return io.NopCloser(bytes.NewReader(raw.Bytes())), true, nil
		},
	}

	ch, cancel := StartLogStream(context.Background(), cli, "tty-1", dockerx.LogOptions{Timestamps: false})
	defer cancel()

	var (
		lines   []dockerx.LogLine
		batches int
		sawEOF  bool
	)
	for ev := range ch {
		require.NoError(t, ev.Err)
		if len(ev.Lines) > 0 {
			batches++
			assert.LessOrEqual(t, len(ev.Lines), logBatchMaxLines)
			lines = append(lines, ev.Lines...)
		}
		if ev.EOF {
			sawEOF = true
		}
	}

	assert.True(t, sawEOF)
	assert.GreaterOrEqual(t, batches, 3)
	require.Len(t, lines, totalLines)
	assert.Equal(t, dockerx.StreamTTY, lines[0].Stream)
	// Timestamps=false must preserve raw line prefix rather than stripping it.
	assert.Equal(t, "2026-11-28T10:00:00Z tty line 0", lines[0].Text)
	assert.True(t, lines[0].Timestamp.IsZero())
}

func TestStartLogStreamErrorPropagation(t *testing.T) {
	wantErr := errors.New("daemon unreachable")
	cli := &fakeDockerClient{
		logsFn: func(context.Context, string, dockerx.LogOptions) (io.ReadCloser, bool, error) {
			return nil, false, wantErr
		},
	}

	ch, cancel := StartLogStream(context.Background(), cli, "c1", dockerx.LogOptions{})
	defer cancel()

	_, sawEOF, gotErr := collectLogEvents(t, ch)
	assert.False(t, sawEOF)
	require.ErrorIs(t, gotErr, wantErr)
}

func TestStartLogStreamCancelNoGoroutineLeak(t *testing.T) {
	for _, isTTY := range []bool{false, true} {
		name := "non-tty"
		if isTTY {
			name = "tty"
		}
		t.Run(name, func(t *testing.T) {
			// Let any unrelated background goroutines settle before capturing baseline.
			runtime.GC()
			time.Sleep(20 * time.Millisecond)
			baseline := runtime.NumGoroutine()

			pr, pw := io.Pipe()
			rc := &trackedReadCloser{
				Reader:  pr,
				closeFn: pr.Close,
			}

			cli := &fakeDockerClient{
				logsFn: func(context.Context, string, dockerx.LogOptions) (io.ReadCloser, bool, error) {
					return rc, isTTY, nil
				},
			}

			ch, cancel := StartLogStream(context.Background(), cli, "c1", dockerx.LogOptions{Follow: true})

			// Write one initial message so the reader is actively inside the read loop.
			if isTTY {
				_, err := pw.Write([]byte("initial tty line\n"))
				require.NoError(t, err)
			} else {
				wOut := stdcopy.NewStdWriter(pw, stdcopy.Stdout)
				_, err := wOut.Write([]byte("initial mux line\n"))
				require.NoError(t, err)
			}

			// Wait for the initial batch (flushes within ~75ms).
			select {
			case ev, ok := <-ch:
				require.True(t, ok)
				require.NotEmpty(t, ev.Lines)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for initial log batch")
			}

			// Cancel while blocked waiting for more bytes from pw.
			cancel()

			done := make(chan struct{})
			go func() {
				for range ch {
				}
				close(done)
			}()

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("log stream channel did not close promptly after cancel")
			}

			_ = pw.Close()
			assert.True(t, rc.closed.Load(), "underlying ReadCloser must be closed on cancel")

			deadline := time.Now().Add(2 * time.Second)
			for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if runtime.NumGoroutine() > baseline {
				_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
				t.Fatalf("goroutines leaked after stream cancellation: got=%d baseline=%d", runtime.NumGoroutine(), baseline)
			}
		})
	}
}
