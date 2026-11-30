package stream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/docker/docker/api/types/container"
)

const statsEventChanCap = 16

// StatsEvent represents a decoded resource sample, a stream error, or stream EOF.
type StatsEvent struct {
	Sample dockerx.StatsSample
	Err    error
	EOF    bool
}

// StartStatsStream opens a streaming container stats connection and decodes
// incremental StatsResponse frames into StatsSample values.
func StartStatsStream(
	ctx context.Context,
	cli dockerx.Client,
	containerID string,
) (<-chan StatsEvent, context.CancelFunc) {
	streamCtx, cancel := context.WithCancel(ctx)
	ch := make(chan StatsEvent, statsEventChanCap)

	go runStatsStream(streamCtx, cli, containerID, ch)
	return ch, cancel
}

func runStatsStream(
	ctx context.Context,
	cli dockerx.Client,
	containerID string,
	ch chan<- StatsEvent,
) {
	defer close(ch)

	rc, err := cli.ContainerStats(ctx, containerID, true)
	if err != nil {
		if ctx.Err() == nil {
			sendStatsEvent(ctx, ch, StatsEvent{Err: err})
		}
		return
	}

	var closeOnce sync.Once
	closeRC := func() {
		closeOnce.Do(func() {
			_ = rc.Close()
		})
	}
	stopAfter := context.AfterFunc(ctx, closeRC)
	defer func() {
		stopAfter()
		closeRC()
	}()

	dec := json.NewDecoder(rc)
	var prev *container.StatsResponse

	for {
		var raw container.StatsResponse
		if err := dec.Decode(&raw); err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, io.EOF) {
				sendStatsEvent(ctx, ch, StatsEvent{EOF: true})
				return
			}
			sendStatsEvent(ctx, ch, StatsEvent{Err: err})
			return
		}

		sample := computeStatsSample(raw, prev)
		prevCopy := raw
		prev = &prevCopy

		if !sendStatsEvent(ctx, ch, StatsEvent{Sample: sample}) {
			return
		}
	}
}

func sendStatsEvent(ctx context.Context, ch chan<- StatsEvent, ev StatsEvent) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func computeStatsSample(cur container.StatsResponse, prev *container.StatsResponse) dockerx.StatsSample {
	memUsage, memLimit, memPercent := computeMemoryStats(cur.MemoryStats)
	netRx, netTx := computeNetworkStats(cur.Networks)
	blockRead, blockWrite := computeBlockIOStats(cur.BlkioStats)

	return dockerx.StatsSample{
		CPUPercent:    computeCPUPercent(cur.CPUStats, cur.PreCPUStats, prev),
		MemUsageBytes: memUsage,
		MemLimitBytes: memLimit,
		MemPercent:    memPercent,
		NetRxBytes:    netRx,
		NetTxBytes:    netTx,
		BlockRead:     blockRead,
		BlockWrite:    blockWrite,
		PIDs:          cur.PidsStats.Current,
		Timestamp:     cur.Read,
	}
}

func computeCPUPercent(cur, pre container.CPUStats, prevSample *container.StatsResponse) float64 {
	var preTotal, preSystem uint64
	switch {
	case pre.SystemUsage > 0:
		preTotal = pre.CPUUsage.TotalUsage
		preSystem = pre.SystemUsage
	case prevSample != nil && prevSample.CPUStats.SystemUsage > 0:
		preTotal = prevSample.CPUStats.CPUUsage.TotalUsage
		preSystem = prevSample.CPUStats.SystemUsage
	default:
		return 0.0
	}

	if cur.CPUUsage.TotalUsage <= preTotal || cur.SystemUsage <= preSystem {
		return 0.0
	}

	cpuDelta := float64(cur.CPUUsage.TotalUsage - preTotal)
	systemDelta := float64(cur.SystemUsage - preSystem)

	onlineCPUs := cur.OnlineCPUs
	if onlineCPUs == 0 {
		onlineCPUs = uint32(len(cur.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}

	return (cpuDelta / systemDelta) * float64(onlineCPUs) * 100.0
}

func computeMemoryStats(mem container.MemoryStats) (usage, limit uint64, percent float64) {
	usage = mem.Usage
	if inactive, ok := mem.Stats["inactive_file"]; ok {
		if inactive < usage {
			usage -= inactive
		}
	} else if cache, ok := mem.Stats["cache"]; ok {
		if cache < usage {
			usage -= cache
		}
	}

	limit = mem.Limit
	if limit > 0 {
		percent = (float64(usage) / float64(limit)) * 100.0
	}
	return usage, limit, percent
}

func computeNetworkStats(networks map[string]container.NetworkStats) (rx, tx uint64) {
	for _, n := range networks {
		rx += n.RxBytes
		tx += n.TxBytes
	}
	return rx, tx
}

func computeBlockIOStats(blk container.BlkioStats) (readBytes, writeBytes uint64) {
	for _, entry := range blk.IoServiceBytesRecursive {
		if strings.EqualFold(entry.Op, "Read") {
			readBytes += entry.Value
		} else if strings.EqualFold(entry.Op, "Write") {
			writeBytes += entry.Value
		}
	}
	return readBytes, writeBytes
}
