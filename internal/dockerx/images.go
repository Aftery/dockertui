package dockerx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/pkg/jsonmessage"
)

const (
	// pullProgressChanCap is the buffer size of the pull progress channel. It is
	// large enough to absorb a burst of layer events so the decoder goroutine is
	// not throttled by a slow UI consumer.
	pullProgressChanCap = 32

	// pullStatusComplete is the terminal status reported once the pull stream
	// has been fully drained to EOF.
	pullStatusComplete = "Pull complete"

	// noneTag is what the daemon reports for an untagged (dangling) image.
	noneTag = "<none>:<none>"
)

// ListImages returns all images known to the daemon mapped into UI-friendly summaries.
func (c *sdkClient) ListImages(ctx context.Context) ([]ImageSummary, error) {
	raw, err := c.sdk.ImageList(ctx, image.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list images (%s): %w", c.endpoint, err)
	}

	out := make([]ImageSummary, 0, len(raw))
	for _, item := range raw {
		out = append(out, mapImageSummary(item))
	}
	sortImages(out)
	return out, nil
}

// ImageRemove deletes an image and returns the deleted/untagged references.
// When the daemon reports a Deleted ID for an entry that reference is preferred,
// otherwise the untagged tag name is returned.
func (c *sdkClient) ImageRemove(ctx context.Context, id string, force, pruneChildren bool) ([]string, error) {
	report, err := c.sdk.ImageRemove(ctx, id, image.RemoveOptions{
		Force:         force,
		PruneChildren: pruneChildren,
	})
	if err != nil {
		return nil, fmt.Errorf("remove image %s (%s): %w", id, c.endpoint, err)
	}

	refs := make([]string, 0, len(report))
	for _, item := range report {
		switch {
		case item.Deleted != "":
			refs = append(refs, item.Deleted)
		case item.Untagged != "":
			refs = append(refs, item.Untagged)
		}
	}
	return refs, nil
}

// ImagePrune removes dangling images and reports how much space was reclaimed.
func (c *sdkClient) ImagePrune(ctx context.Context) (PruneReport, error) {
	report, err := c.sdk.ImagesPrune(ctx, filters.NewArgs())
	if err != nil {
		return PruneReport{}, fmt.Errorf("prune images (%s): %w", c.endpoint, err)
	}
	return PruneReport{
		ItemsDeleted:   len(report.ImagesDeleted),
		SpaceReclaimed: report.SpaceReclaimed,
	}, nil
}

// ImagePull starts pulling ref and streams decoded progress events.
//
// The returned channel is closed when the pull finishes, fails, or the caller
// invokes the returned CancelFunc. In-stream daemon errors (JSON "errorDetail")
// are surfaced as a PullProgress with Err set; they are never swallowed.
//
// The caller owns the cancellation: always call the CancelFunc when done
// watching the progress (it is safe to call multiple times, including after the
// stream has completed).
func (c *sdkClient) ImagePull(ctx context.Context, ref string) (<-chan PullProgress, context.CancelFunc, error) {
	pullCtx, cancel := context.WithCancel(ctx)

	rc, err := c.sdk.ImagePull(pullCtx, ref, image.PullOptions{})
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("pull image %s (%s): %w", ref, c.endpoint, err)
	}

	ch := make(chan PullProgress, pullProgressChanCap)
	go runImagePull(pullCtx, cancel, c.endpoint, ref, rc, ch)
	return ch, cancel, nil
}

// runImagePull decodes the Engine API JSON pull stream until EOF, an in-stream
// error, a decode failure, or cancellation.
func runImagePull(
	ctx context.Context,
	cancel context.CancelFunc,
	endpoint string,
	ref string,
	rc io.ReadCloser,
	out chan<- PullProgress,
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

	dec := json.NewDecoder(rc)
	for {
		var msg jsonmessage.JSONMessage
		if err := dec.Decode(&msg); err != nil {
			switch {
			case errors.Is(err, io.EOF):
				sendPullProgress(ctx, out, PullProgress{
					Status: pullStatusComplete,
					Done:   true,
				})
			case ctx.Err() != nil:
				// Cancelled by the caller: stay silent instead of reporting a
				// spurious read error from the closed body.
			default:
				sendPullProgress(ctx, out, PullProgress{
					Err: fmt.Errorf("read pull stream for image %s (%s): %w", ref, endpoint, err),
				})
			}
			return
		}

		ev := PullProgress{
			Status: msg.Status,
			ID:     msg.ID,
		}
		if msg.Progress != nil {
			ev.Current = msg.Progress.Current
			ev.Total = msg.Progress.Total
		}

		if err := jsonMessageError(msg); err != nil {
			ev.Err = fmt.Errorf("pull image %s (%s): %w", ref, endpoint, err)
			sendPullProgress(ctx, out, ev)
			return
		}

		if !sendPullProgress(ctx, out, ev) {
			return
		}
	}
}

// jsonMessageError converts the current ("errorDetail") and legacy ("error")
// in-stream error fields of a JSONMessage into one error, or nil when the frame
// is not an error frame.
func jsonMessageError(msg jsonmessage.JSONMessage) error {
	if msg.Error != nil {
		if msg.Error.Message != "" {
			return msg.Error
		}
		return fmt.Errorf("image pull failed (code %d)", msg.Error.Code)
	}
	// Legacy daemons send a top-level "error" string instead of errorDetail.
	// JSONMessage.ErrorMessage is deprecated but is the only field carrying it;
	// keep the fallback until Engine API support for legacy frames is dropped.
	if legacy := msg.ErrorMessage; legacy != "" { //nolint:staticcheck // SA1019: only field carrying the legacy "error" string
		return errors.New(legacy)
	}
	return nil
}

func sendPullProgress(ctx context.Context, ch chan<- PullProgress, ev PullProgress) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func mapImageSummary(item image.Summary) ImageSummary {
	repoTags := make([]string, 0, len(item.RepoTags))
	for _, tag := range item.RepoTags {
		if tag != "" {
			repoTags = append(repoTags, tag)
		}
	}

	return ImageSummary{
		ID:         item.ID,
		ShortID:    shortID(item.ID),
		RepoTags:   repoTags,
		Size:       item.Size,
		Created:    time.Unix(item.Created, 0),
		Containers: item.Containers,
		Dangling:   len(repoTags) == 0 || repoTags[0] == noneTag,
	}
}

// sortImages orders images the way the TUI presents them: newest first, then by
// the primary repo tag so the order stays stable across refreshes.
func sortImages(items []ImageSummary) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].Created.Equal(items[j].Created) {
			return items[i].Created.After(items[j].Created)
		}
		return primaryImageTag(items[i]) < primaryImageTag(items[j])
	})
}

func primaryImageTag(item ImageSummary) string {
	if len(item.RepoTags) > 0 {
		return item.RepoTags[0]
	}
	return ""
}
