package dockerx_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Integration smoke tests against a real Docker daemon.
//
//	DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/
//
// These are skipped by default so CI and unit test runs stay hermetic.
func requireDaemon(t *testing.T) dockerx.Client {
	t.Helper()
	if os.Getenv("DOCKER_INTEGRATION") != "1" {
		t.Skip("set DOCKER_INTEGRATION=1 to run integration tests against a real daemon")
	}

	url, _ := config.DetectLocalEndpoint()
	cli, err := dockerx.New(dockerx.Options{
		Host: config.HostConfig{Name: "integration", URL: url},
	})
	require.NoError(t, err, "create docker client for %s", url)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, cli.Ping(ctx), "daemon must be reachable at %s", url)
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestIntegrationPingAndList(t *testing.T) {
	cli := requireDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	list, err := cli.ListContainers(ctx, true)
	require.NoError(t, err)
	t.Logf("endpoint=%s containers=%d", cli.Endpoint(), len(list))

	seen := map[string]bool{}
	for _, c := range list {
		assert.NotEmpty(t, c.ID)
		assert.Len(t, c.ShortID, 12)
		assert.NotEmpty(t, c.Name)
		assert.NotEmpty(t, c.Image)
		assert.NotEmpty(t, c.State)
		seen[c.State] = true
		t.Logf("  %-14s %-12s %-30s %-10s %v", c.Name, c.ShortID, c.Image, c.State, c.Ports)
	}
	if len(list) == 0 {
		t.Log("no containers present; listing path still verified")
	}
}

func TestIntegrationInspectLogsAndStats(t *testing.T) {
	cli := requireDaemon(t)
	listCtx, cancelList := context.WithTimeout(context.Background(), 15*time.Second)
	list, err := cli.ListContainers(listCtx, true)
	cancelList()
	require.NoError(t, err)
	require.NotEmpty(t, list, "need at least one container to inspect")

	// Prefer a running container for logs/stats; fall back to any container.
	target := list[0]
	for _, c := range list {
		if c.State == "running" {
			target = c
			break
		}
	}

	t.Run("inspect", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		det, err := cli.ContainerInspect(ctx, target.ID)
		require.NoError(t, err)
		assert.Equal(t, target.ID, det.ID)
		assert.NotEmpty(t, det.Name)
		assert.NotEmpty(t, det.Image)
		assert.NotEmpty(t, det.State)
		t.Logf("inspect: name=%s state=%s platform=%s restarts=%d tty=%v env=%d mounts=%d networks=%v ip=%s",
			det.Name, det.State, det.Platform, det.RestartCount, det.TTY,
			len(det.Env), len(det.Mounts), det.Networks, det.IPAddress)

		if target.State == "running" {
			assert.NotEmpty(t, det.StartedAt)
		}
	})

	t.Run("logs", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		ch, stop := stream.StartLogStream(ctx, cli, target.ID, dockerx.LogOptions{
			Follow:     false,
			Tail:       "20",
			Timestamps: true,
		})
		defer stop()

		var lines []dockerx.LogLine
		var gotEOF bool
		deadline := time.After(15 * time.Second)
	loop:
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					gotEOF = true
					break loop
				}
				if ev.Err != nil {
					require.NoError(t, ev.Err, "log stream error")
				}
				if ev.EOF {
					gotEOF = true
					break loop
				}
				lines = append(lines, ev.Lines...)
			case <-deadline:
				t.Fatal("timed out reading logs")
			}
		}

		assert.True(t, gotEOF, "log stream should terminate with EOF for a non-follow stream")
		t.Logf("log lines read: %d (first %d shown)", len(lines), min(len(lines), 3))
		for i, ln := range lines {
			if i >= 3 {
				break
			}
			// Non-TTY containers must be demultiplexed: text must not start with a
			// raw binary frame header byte.
			assert.NotContains(t, ln.Text, "\x01\x00\x00\x00")
			t.Logf("  [%s] ts=%s %q", ln.Stream, ln.Timestamp.Format(time.RFC3339), ln.Text)
		}
	})

	t.Run("stats", func(t *testing.T) {
		if target.State != "running" {
			t.Skip("container is not running; stats stream requires a running container")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		ch, stop := stream.StartStatsStream(ctx, cli, target.ID)
		defer stop()

		deadline := time.After(20 * time.Second)
		var samples []dockerx.StatsSample
		for len(samples) < 2 {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("stats stream closed after %d samples", len(samples))
				}
				if ev.Err != nil {
					require.NoError(t, ev.Err, "stats stream error")
				}
				if !ev.EOF {
					samples = append(samples, ev.Sample)
				}
			case <-deadline:
				t.Fatalf("timed out waiting for stats samples (got %d)", len(samples))
			}
		}

		for i, s := range samples {
			assert.GreaterOrEqual(t, s.CPUPercent, 0.0)
			assert.LessOrEqual(t, s.CPUPercent, 100.0*float64(max(s.PIDs, 1)))
			assert.LessOrEqual(t, s.MemPercent, 100.0)
			if s.MemLimitBytes > 0 {
				assert.LessOrEqual(t, s.MemUsageBytes, s.MemLimitBytes)
			}
			t.Logf("sample[%d]: cpu=%.2f%% mem=%.1fMiB/%.1fMiB (%.2f%%) net=rx%.1fKiB tx%.1fKiB pids=%d",
				i, s.CPUPercent,
				float64(s.MemUsageBytes)/(1<<20), float64(s.MemLimitBytes)/(1<<20), s.MemPercent,
				float64(s.NetRxBytes)/1024, float64(s.NetTxBytes)/1024, s.PIDs)
		}
	})
}

func TestIntegrationPhase3HostManagerLocal(t *testing.T) {
	if os.Getenv("DOCKER_INTEGRATION") != "1" {
		t.Skip("set DOCKER_INTEGRATION=1 to run integration tests against a real daemon")
	}
	cfg := config.Default()
	m, err := dockerx.NewHostManager(dockerx.HostManagerOptions{Config: cfg})
	require.NoError(t, err)
	defer func() { require.NoError(t, m.Close()) }()

	host, cli := m.Current()
	require.NotNil(t, cli)
	assert.Equal(t, config.DefaultHostName, host.Name)
	assert.NotEmpty(t, host.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, cli.Ping(ctx), "default host manager client must reach %s", host.URL)
}

// TestIntegrationEventsLifecycle subscribes without mutating any daemon resources.
// An idle daemon is valid, so absence of events is not a failure.
func TestIntegrationEventsLifecycle(t *testing.T) {
	cli := requireDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch, stop := stream.StartEventStream(ctx, cli)
	defer stop()

	eventCount := 0
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
loop:
	for {
		select {
		case event, ok := <-ch:
			if !ok {
				t.Fatal("event stream closed before cancellation")
			}
			require.NoError(t, event.Err)
			assert.False(t, event.EOF, "live subscription should not end while the daemon is connected")
			eventCount++
		case <-timer.C:
			break loop
		}
	}
	t.Logf("observed %d daemon events in 2 seconds (zero is valid)", eventCount)

	cancel()
	done := make(chan struct{})
	go func() {
		for range ch {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("event stream did not close after cancellation")
	}
}

func TestIntegrationNotFound(t *testing.T) {
	cli := requireDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := cli.ContainerInspect(ctx, "dockertui-does-not-exist")
	require.Error(t, err)
	assert.True(t, dockerx.IsNotFound(err), "missing container should map to IsNotFound, got: %v", err)
}

// TestIntegrationPhase4AReadOnly exercises the Phase 4A read-only surfaces
// against a real daemon. It never prunes, creates, builds, tags, or otherwise
// mutates daemon state.
func TestIntegrationPhase4AReadOnly(t *testing.T) {
	cli := requireDaemon(t)

	t.Run("diskusage", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		report, err := cli.DiskUsage(ctx)
		require.NoError(t, err)
		t.Logf("layersSize=%d images=%d containers=%d volumes=%d",
			report.LayersSize, len(report.Images), len(report.Containers), len(report.Volumes))

		assert.GreaterOrEqual(t, report.LayersSize, int64(0))

		// Images/containers from /system/df must map cleanly.
		for _, img := range report.Images {
			assert.NotEmpty(t, img.ID)
			assert.Len(t, img.ShortID, 12)
			assert.GreaterOrEqual(t, img.Size, int64(0))
		}
		for _, c := range report.Containers {
			assert.NotEmpty(t, c.ID)
			assert.NotEmpty(t, c.Name)
		}

		// This is the key Phase 4A fix: /system/df carries UsageData, so a local
		// driver volume must report a non-negative Size. RefCount may still be -1
		// on some daemons, so only assert Size >= 0 for local volumes.
		for _, v := range report.Volumes {
			assert.NotEmpty(t, v.Name)
			if v.Driver == "local" {
				assert.GreaterOrEqual(t, v.SizeBytes, int64(0),
					"volume %q: /system/df should report a non-negative Size for local driver", v.Name)
			}
			t.Logf("  volume %-30s driver=%-8s size=%d refs=%d mount=%s",
				v.Name, v.Driver, v.SizeBytes, v.RefCount, v.Mountpoint)
		}
	})

	t.Run("systemprune_noop", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		report, err := cli.SystemPrune(ctx, dockerx.SystemPruneOptions{})
		require.NoError(t, err)
		assert.Equal(t, 0, report.ContainersDeleted)
		assert.Equal(t, 0, report.ImagesDeleted)
		assert.Equal(t, 0, report.NetworksDeleted)
		assert.Equal(t, 0, report.VolumesDeleted)
		assert.Equal(t, 0, report.BuildCacheDeleted)
		assert.Equal(t, uint64(0), report.SpaceReclaimed)
		assert.Empty(t, report.Errs)
		assert.Empty(t, report.PerResource)
	})
}

// TestIntegrationPhase2ListReadOnly exercises the Phase 2 list endpoints against
// a real daemon. It is strictly read-only: nothing is pulled, removed or pruned.
//
//	DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/
func TestIntegrationPhase2ListReadOnly(t *testing.T) {
	cli := requireDaemon(t)

	t.Run("images", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		images, err := cli.ListImages(ctx)
		require.NoError(t, err)
		t.Logf("images=%d", len(images))

		for i, img := range images {
			// Every image must carry a full ID and a 12 char short ID with no
			// "sha256:" prefix.
			assert.NotEmpty(t, img.ID)
			assert.Len(t, img.ShortID, 12)
			assert.NotContains(t, img.ShortID, "sha256:")
			if i < 5 {
				t.Logf("  %-12s size=%-10d dangling=%-5v tags=%v containers=%d",
					img.ShortID, img.Size, img.Dangling, img.RepoTags, img.Containers)
			}
		}
		if len(images) == 0 {
			t.Log("no images present; listing path still verified")
		}

		// Newest first.
		for i := 1; i < len(images); i++ {
			assert.False(t, images[i].Created.After(images[i-1].Created),
				"images must be sorted by Created descending")
		}
	})

	t.Run("networks", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		nets, err := cli.ListNetworks(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, nets, "a live daemon always has at least one network")
		t.Logf("networks=%d", len(nets))

		// The Engine list endpoint omits the Containers field, so every summary
		// must report -1 (unknown). A 0 here would mean mapNetworkSummary treats
		// the nil map as an empty one and silently under-reports usage.
		for _, n := range nets {
			assert.Len(t, n.ShortID, 12)
			assert.NotEmpty(t, n.Name)
			assert.NotEmpty(t, n.Driver)
			assert.NotEmpty(t, n.Scope)
			assert.Equal(t, -1, n.Containers,
				"network %q: list endpoint omits container counts, expected unknown (-1)", n.Name)
			t.Logf("  %-12s %-22s driver=%-8s scope=%-6s internal=%-5v attachable=%-5v containers=%d",
				n.ShortID, n.Name, n.Driver, n.Scope, n.Internal, n.Attachable, n.Containers)
		}

		// Sorted by name.
		for i := 1; i < len(nets); i++ {
			assert.LessOrEqual(t, nets[i-1].Name, nets[i].Name, "networks must be sorted by name")
		}
	})

	t.Run("volumes", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		vols, err := cli.ListVolumes(ctx)
		require.NoError(t, err)
		t.Logf("volumes=%d", len(vols))

		for _, v := range vols {
			assert.NotEmpty(t, v.Name)
			assert.NotEmpty(t, v.Driver)
			// UsageData is only populated by /system/df, so -1 is the norm here.
			assert.GreaterOrEqual(t, v.SizeBytes, int64(-1))
			assert.GreaterOrEqual(t, v.RefCount, int64(-1))
			t.Logf("  %-30s driver=%-8s scope=%-6s size=%d refs=%d mount=%s",
				v.Name, v.Driver, v.Scope, v.SizeBytes, v.RefCount, v.Mountpoint)
		}
		if len(vols) == 0 {
			t.Log("no volumes present; listing path still verified")
		}

		// Sorted by name.
		for i := 1; i < len(vols); i++ {
			assert.LessOrEqual(t, vols[i-1].Name, vols[i].Name, "volumes must be sorted by name")
		}
	})
}
