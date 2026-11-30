package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"runtime/pprof"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartStatsStreamPreCPUAndCgroupMetrics(t *testing.T) {
	ts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	frame1 := container.StatsResponse{
		Read: ts,
		CPUStats: container.CPUStats{
			CPUUsage: container.CPUUsage{
				TotalUsage: 200_000_000,
			},
			SystemUsage: 2_000_000_000,
			OnlineCPUs:  2,
		},
		PreCPUStats: container.CPUStats{
			CPUUsage: container.CPUUsage{
				TotalUsage: 100_000_000,
			},
			SystemUsage: 1_000_000_000,
		},
		MemoryStats: container.MemoryStats{
			Usage: 150 * 1024 * 1024,
			Limit: 512 * 1024 * 1024,
			Stats: map[string]uint64{
				"inactive_file": 22 * 1024 * 1024,
			},
		},
		Networks: map[string]container.NetworkStats{
			"eth0": {RxBytes: 1000, TxBytes: 2000},
			"eth1": {RxBytes: 500, TxBytes: 300},
		},
		BlkioStats: container.BlkioStats{
			IoServiceBytesRecursive: []container.BlkioStatEntry{
				{Op: "Read", Value: 4096},
				{Op: "read", Value: 1024},
				{Op: "Write", Value: 2048},
				{Op: "Sync", Value: 9999},
			},
		},
		PidsStats: container.PidsStats{Current: 42},
	}

	// cgroup v1 fallback ("cache") and PercpuUsage CPU count fallback
	frame2 := container.StatsResponse{
		Read: ts.Add(time.Second),
		CPUStats: container.CPUStats{
			CPUUsage: container.CPUUsage{
				TotalUsage:  500_000_000,
				PercpuUsage: []uint64{1, 2, 3, 4},
			},
			SystemUsage: 3_000_000_000,
		},
		PreCPUStats: container.CPUStats{
			CPUUsage: container.CPUUsage{
				TotalUsage: 200_000_000,
			},
			SystemUsage: 2_000_000_000,
		},
		MemoryStats: container.MemoryStats{
			Usage: 200,
			Limit: 1000,
			Stats: map[string]uint64{
				"cache": 50,
			},
		},
	}

	var payload bytes.Buffer
	require.NoError(t, json.NewEncoder(&payload).Encode(frame1))
	require.NoError(t, json.NewEncoder(&payload).Encode(frame2))

	cli := &fakeDockerClient{
		statsFn: func(_ context.Context, id string, stream bool) (io.ReadCloser, error) {
			assert.Equal(t, "c1", id)
			assert.True(t, stream)
			return io.NopCloser(bytes.NewReader(payload.Bytes())), nil
		},
	}

	ch, cancel := StartStatsStream(context.Background(), cli, "c1")
	defer cancel()

	var (
		samples []dockerx.StatsSample
		sawEOF  bool
	)
	for ev := range ch {
		require.NoError(t, ev.Err)
		if ev.EOF {
			sawEOF = true
			continue
		}
		samples = append(samples, ev.Sample)
	}

	assert.True(t, sawEOF)
	require.Len(t, samples, 2)

	// Frame 1: cpuDelta=100M, sysDelta=1000M, onlineCPUs=2 -> 20.0%
	assert.InDelta(t, 20.0, samples[0].CPUPercent, 1e-6)
	assert.Equal(t, uint64(128*1024*1024), samples[0].MemUsageBytes)
	assert.Equal(t, uint64(512*1024*1024), samples[0].MemLimitBytes)
	assert.InDelta(t, 25.0, samples[0].MemPercent, 1e-6)
	assert.Equal(t, uint64(1500), samples[0].NetRxBytes)
	assert.Equal(t, uint64(2300), samples[0].NetTxBytes)
	assert.Equal(t, uint64(5120), samples[0].BlockRead)
	assert.Equal(t, uint64(2048), samples[0].BlockWrite)
	assert.Equal(t, uint64(42), samples[0].PIDs)
	assert.Equal(t, ts, samples[0].Timestamp)

	// Frame 2: cpuDelta=300M, sysDelta=1000M, len(PercpuUsage)=4 -> 120.0%
	assert.InDelta(t, 120.0, samples[1].CPUPercent, 1e-6)
	assert.Equal(t, uint64(150), samples[1].MemUsageBytes)
	assert.InDelta(t, 15.0, samples[1].MemPercent, 1e-6)
}

func TestStartStatsStreamDifferentialCPUFallback(t *testing.T) {
	// PreCPUStats is zeroed on all frames; first frame yields 0%, second uses previous frame.
	f1 := container.StatsResponse{
		CPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 1_000_000_000},
			SystemUsage: 10_000_000_000,
			OnlineCPUs:  1,
		},
	}
	f2 := container.StatsResponse{
		CPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 1_250_000_000},
			SystemUsage: 11_000_000_000,
			OnlineCPUs:  1,
		},
	}

	var payload bytes.Buffer
	require.NoError(t, json.NewEncoder(&payload).Encode(f1))
	require.NoError(t, json.NewEncoder(&payload).Encode(f2))

	cli := &fakeDockerClient{
		statsFn: func(context.Context, string, bool) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(payload.Bytes())), nil
		},
	}

	ch, cancel := StartStatsStream(context.Background(), cli, "c1")
	defer cancel()

	var samples []dockerx.StatsSample
	for ev := range ch {
		require.NoError(t, ev.Err)
		if !ev.EOF {
			samples = append(samples, ev.Sample)
		}
	}

	require.Len(t, samples, 2)
	assert.Equal(t, 0.0, samples[0].CPUPercent)
	// cpuDelta=0.25e9, sysDelta=1e9, cpus=1 -> 25.0%
	assert.InDelta(t, 25.0, samples[1].CPUPercent, 1e-6)
}

func TestStartStatsStreamErrorPropagation(t *testing.T) {
	wantErr := errors.New("stats failed")
	cli := &fakeDockerClient{
		statsFn: func(context.Context, string, bool) (io.ReadCloser, error) {
			return nil, wantErr
		},
	}

	ch, cancel := StartStatsStream(context.Background(), cli, "c1")
	defer cancel()

	var gotErr error
	for ev := range ch {
		assert.False(t, ev.EOF)
		if ev.Err != nil {
			gotErr = ev.Err
		}
	}
	require.ErrorIs(t, gotErr, wantErr)
}

func TestStartStatsStreamCancelNoGoroutineLeak(t *testing.T) {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	pr, pw := io.Pipe()
	rc := &trackedReadCloser{
		Reader:  pr,
		closeFn: pr.Close,
	}

	cli := &fakeDockerClient{
		statsFn: func(context.Context, string, bool) (io.ReadCloser, error) {
			return rc, nil
		},
	}

	ch, cancel := StartStatsStream(context.Background(), cli, "c1")

	require.NoError(t, json.NewEncoder(pw).Encode(container.StatsResponse{
		PidsStats: container.PidsStats{Current: 7},
	}))

	select {
	case ev, ok := <-ch:
		require.True(t, ok)
		require.NoError(t, ev.Err)
		assert.Equal(t, uint64(7), ev.Sample.PIDs)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first stats sample")
	}

	// Cancel while decoder is blocked waiting for the next JSON frame.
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
		t.Fatal("stats stream channel did not close promptly after cancel")
	}

	_ = pw.Close()
	assert.True(t, rc.closed.Load(), "underlying ReadCloser must be closed on cancel")

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.NumGoroutine() > baseline {
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
		t.Fatalf("goroutines leaked after stats stream cancellation: got=%d baseline=%d", runtime.NumGoroutine(), baseline)
	}
}
