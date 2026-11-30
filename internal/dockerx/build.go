package dockerx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/docker/docker/api/types/build"
	"github.com/docker/docker/pkg/jsonmessage"
)

const (
	// buildProgressChanCap mirrors pullProgressChanCap so a burst of build
	// frames is not throttled by a slow UI consumer.
	buildProgressChanCap = pullProgressChanCap

	// buildStatusComplete is the terminal status reported once the build stream
	// has been fully drained to EOF.
	buildStatusComplete = "Build complete"
)

// ImageBuild starts a build from tarContext and streams decoded progress events.
//
// The returned channel is closed when the build finishes, fails, or the caller
// invokes the returned CancelFunc. In-stream daemon errors (JSON "errorDetail")
// are surfaced as a BuildProgress with Err set; they are never swallowed. The
// caller owns cancellation and should always call the CancelFunc when done.
func (c *sdkClient) ImageBuild(ctx context.Context, tarContext io.Reader, opts ImageBuildOptions) (<-chan BuildProgress, context.CancelFunc, error) {
	buildCtx, cancel := context.WithCancel(ctx)

	resp, err := c.sdk.ImageBuild(buildCtx, tarContext, build.ImageBuildOptions{
		Tags:       opts.Tags,
		Dockerfile: opts.Dockerfile,
		NoCache:    opts.NoCache,
		PullParent: opts.PullParent,
		Labels:     opts.Labels,
		BuildArgs:  stringPtrMap(opts.BuildArgs),
	})
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("build image (%s): %w", c.endpoint, err)
	}

	ch := make(chan BuildProgress, buildProgressChanCap)
	go runImageBuild(buildCtx, cancel, c.endpoint, opts.Tags, resp.Body, ch)
	return ch, cancel, nil
}

// ImageTag applies target as a new tag for source.
func (c *sdkClient) ImageTag(ctx context.Context, source, target string) error {
	if err := c.sdk.ImageTag(ctx, source, target); err != nil {
		return fmt.Errorf("tag image %s as %s (%s): %w", source, target, c.endpoint, err)
	}
	return nil
}

// runImageBuild decodes the Engine API JSON build stream until EOF, an in-stream
// error, a decode failure, or cancellation.
func runImageBuild(
	ctx context.Context,
	cancel context.CancelFunc,
	endpoint string,
	tags []string,
	rc io.ReadCloser,
	out chan<- BuildProgress,
) {
	defer close(out)
	defer cancel()

	// Closing the reader unblocks a Decode that is waiting on network I/O once
	// the caller cancels, so the goroutine cannot get stuck.
	stopClose := context.AfterFunc(ctx, func() { _ = rc.Close() })
	defer func() {
		stopClose()
		_ = rc.Close()
	}()

	ref := buildRef(tags)

	dec := json.NewDecoder(rc)
	for {
		var msg jsonmessage.JSONMessage
		if err := dec.Decode(&msg); err != nil {
			switch {
			case errors.Is(err, io.EOF):
				sendBuildProgress(ctx, out, BuildProgress{
					Status: buildStatusComplete,
					Done:   true,
				})
			case ctx.Err() != nil:
				// Cancelled by the caller: stay silent instead of reporting a
				// spurious read error from the closed body.
			default:
				sendBuildProgress(ctx, out, BuildProgress{
					Err: fmt.Errorf("read build stream for image %s (%s): %w", ref, endpoint, err),
				})
			}
			return
		}

		ev := BuildProgress{
			Status: msg.Status,
			ID:     msg.ID,
		}
		if msg.Progress != nil {
			ev.Current = msg.Progress.Current
			ev.Total = msg.Progress.Total
		}

		if err := jsonMessageError(msg); err != nil {
			ev.Err = fmt.Errorf("build image %s (%s): %w", ref, endpoint, err)
			sendBuildProgress(ctx, out, ev)
			return
		}

		if !sendBuildProgress(ctx, out, ev) {
			return
		}
	}
}

func buildRef(tags []string) string {
	if len(tags) > 0 && tags[0] != "" {
		return tags[0]
	}
	return "<untagged>"
}

func sendBuildProgress(ctx context.Context, ch chan<- BuildProgress, ev BuildProgress) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func stringPtrMap(in map[string]string) map[string]*string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]*string, len(in))
	for k, v := range in {
		v := v
		out[k] = &v
	}
	return out
}
