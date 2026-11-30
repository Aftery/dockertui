package stream

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/docker/docker/pkg/stdcopy"
)

const (
	logBatchMaxLines      = 64
	logBatchFlushInterval = 75 * time.Millisecond
	logEventChanCap       = 64
	logLineChanCap        = 128
)

// LogEvent represents a batch of log lines, a stream error, or stream EOF.
type LogEvent struct {
	Lines []dockerx.LogLine
	Err   error
	EOF   bool
}

// StartLogStream opens and reads container logs asynchronously, demultiplexing non-TTY
// streams via stdcopy and batching sanitized lines onto the returned channel.
// Calling the returned CancelFunc closes the underlying reader and stops all goroutines.
func StartLogStream(
	ctx context.Context,
	cli dockerx.Client,
	containerID string,
	opts dockerx.LogOptions,
) (<-chan LogEvent, context.CancelFunc) {
	streamCtx, cancel := context.WithCancel(ctx)
	ch := make(chan LogEvent, logEventChanCap)

	go runLogStream(streamCtx, cli, containerID, opts, ch)
	return ch, cancel
}

func runLogStream(
	ctx context.Context,
	cli dockerx.Client,
	containerID string,
	opts dockerx.LogOptions,
	ch chan<- LogEvent,
) {
	defer close(ch)

	rc, isTTY, err := cli.ContainerLogs(ctx, containerID, opts)
	if err != nil {
		if ctx.Err() == nil {
			sendLogEvent(ctx, ch, LogEvent{Err: err})
		}
		return
	}

	lineCh := make(chan dockerx.LogLine, logLineChanCap)

	var (
		closeOnce sync.Once
		stdoutR   *io.PipeReader
		stdoutW   *io.PipeWriter
		stderrR   *io.PipeReader
		stderrW   *io.PipeWriter
		readersWG sync.WaitGroup
		errCh     = make(chan error, 1)
	)

	if !isTTY {
		stdoutR, stdoutW = io.Pipe()
		stderrR, stderrW = io.Pipe()
	}

	closeAll := func() {
		closeOnce.Do(func() {
			_ = rc.Close()
			if stdoutR != nil {
				_ = stdoutR.Close()
			}
			if stderrR != nil {
				_ = stderrR.Close()
			}
		})
	}
	stopAfter := context.AfterFunc(ctx, closeAll)
	defer func() {
		stopAfter()
		closeAll()
	}()

	if !isTTY {
		copyDone := make(chan error, 1)
		go func() {
			_, copyErr := stdcopy.StdCopy(stdoutW, stderrW, rc)
			_ = stdoutW.Close()
			_ = stderrW.Close()
			copyDone <- copyErr
		}()

		readersWG.Add(2)
		go func() {
			defer readersWG.Done()
			_ = readLogLines(ctx, stdoutR, dockerx.StreamStdout, opts.Timestamps, lineCh)
		}()
		go func() {
			defer readersWG.Done()
			_ = readLogLines(ctx, stderrR, dockerx.StreamStderr, opts.Timestamps, lineCh)
		}()

		go func() {
			readersWG.Wait()
			errCh <- <-copyDone
			close(lineCh)
		}()
	} else {
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			defer close(lineCh)
			errCh <- readLogLines(ctx, rc, dockerx.StreamTTY, opts.Timestamps, lineCh)
		}()
	}

	batchLogLines(ctx, lineCh, ch)

	// Ensure all reader/demux goroutines have exited before emitting terminal events or closing ch.
	closeAll()
	readersWG.Wait()

	streamErr := <-errCh
	if ctx.Err() != nil {
		return
	}
	if streamErr != nil {
		sendLogEvent(ctx, ch, LogEvent{Err: streamErr})
		return
	}
	sendLogEvent(ctx, ch, LogEvent{EOF: true})
}

func readLogLines(
	ctx context.Context,
	r io.Reader,
	kind dockerx.LogStreamKind,
	parseTimestamps bool,
	out chan<- dockerx.LogLine,
) error {
	br := bufio.NewReader(r)
	for {
		raw, err := br.ReadBytes('\n')
		if len(raw) > 0 {
			line := buildLogLine(kind, raw, parseTimestamps)
			select {
			case out <- line:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func buildLogLine(kind dockerx.LogStreamKind, raw []byte, parseTimestamps bool) dockerx.LogLine {
	text := SanitizeUTF8(raw)
	line := dockerx.LogLine{
		Stream: kind,
		Text:   text,
	}
	if parseTimestamps && text != "" {
		if tsStr, rest, ok := strings.Cut(text, " "); ok {
			if ts, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
				line.Timestamp = ts
				line.Text = rest
			}
		}
	}
	return line
}

func batchLogLines(ctx context.Context, in <-chan dockerx.LogLine, out chan<- LogEvent) {
	batch := make([]dockerx.LogLine, 0, logBatchMaxLines)
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)

	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
			timerC = nil
		}
	}
	defer stopTimer()

	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		toSend := batch
		batch = make([]dockerx.LogLine, 0, logBatchMaxLines)
		return sendLogEvent(ctx, out, LogEvent{Lines: toSend})
	}

	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-in:
			if !ok {
				flush()
				return
			}
			batch = append(batch, line)
			if len(batch) >= logBatchMaxLines {
				stopTimer()
				if !flush() {
					return
				}
			} else if timer == nil {
				timer = time.NewTimer(logBatchFlushInterval)
				timerC = timer.C
			}
		case <-timerC:
			timer = nil
			timerC = nil
			if !flush() {
				return
			}
		}
	}
}

func sendLogEvent(ctx context.Context, ch chan<- LogEvent, ev LogEvent) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}
