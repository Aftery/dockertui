package dockerx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/docker/docker/api/types/events"
)

// DockerEvent is the UI-facing representation of a Docker daemon event.
type DockerEvent struct {
	Type            string
	Action          string
	ActorID         string
	ActorAttributes map[string]string
	Timestamp       time.Time
}

const eventChanBuffer = 16

// Events opens a daemon event subscription. It returns as soon as the SDK has
// accepted the subscription; callers must cancel ctx to stop the stream.
//
// Both returned channels are closed when the subscription ends. The SDK's event
// and error channels are merged by an internal goroutine so a consumer that only
// reads events can never deadlock the SDK on its error channel.
// Events opens a daemon event subscription. It returns as soon as the SDK has
// accepted the subscription; callers must cancel ctx to stop the stream.
//
// Both returned channels are closed when the subscription ends. The SDK's event
// and error channels are merged by an internal goroutine so a consumer that only
// reads events can never deadlock the SDK on its error channel.
//
// The Docker SDK's Events() blocks until the daemon returns response headers. To
// keep this method cancellable (and to avoid a leaked goroutine if the daemon
// never answers), that call runs in its own goroutine and the caller waits on
// ctx as well.
func (c *sdkClient) Events(ctx context.Context) (<-chan DockerEvent, <-chan error, error) {
	out := make(chan DockerEvent, eventChanBuffer)
	outErrs := make(chan error, 1)

	type sdkPair struct {
		events <-chan events.Message
		errs   <-chan error
	}
	ready := make(chan sdkPair, 1)

	go func() {
		sdkEvents, sdkErrs := c.sdk.Events(ctx, events.ListOptions{})
		select {
		case ready <- sdkPair{events: sdkEvents, errs: sdkErrs}:
		case <-ctx.Done():
		}
	}()

	var pair sdkPair
	select {
	case pair = <-ready:
	case <-ctx.Done():
		return nil, nil, c.eventError("subscribe", ctx.Err())
	}

	go func() {
		defer close(out)
		defer close(outErrs)

		sdkEvents, sdkErrs := pair.events, pair.errs
		eventsOpen, errsOpen := sdkEvents != nil, sdkErrs != nil
		for eventsOpen || errsOpen {
			// Cancellation wins over a ready send so a cancelled subscription
			// never emits further events.
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-sdkEvents:
				if !ok {
					eventsOpen = false
					sdkEvents = nil
					continue
				}
				select {
				case out <- mapDockerEvent(msg):
				case <-ctx.Done():
					return
				}
			case err, ok := <-sdkErrs:
				if !ok {
					errsOpen = false
					sdkErrs = nil
					continue
				}
				// io.EOF is the daemon closing the stream normally.
				if err == nil || errors.Is(err, io.EOF) {
					continue
				}
				recordEventError(ctx, outErrs, c.eventError("read", err))
			}
		}
	}()

	return out, outErrs, nil
}

// recordEventError publishes a stream failure on the (single-slot) error channel
// without ever blocking the merge loop.
func recordEventError(ctx context.Context, errs chan<- error, err error) {
	select {
	case errs <- err:
	case <-ctx.Done():
	default:
	}
}

func (c *sdkClient) eventError(operation string, err error) error {
	return fmt.Errorf("docker events %s (%s): %w", operation, c.endpoint, err)
}

func mapDockerEvent(msg events.Message) DockerEvent {
	attributes := make(map[string]string, len(msg.Actor.Attributes))
	for k, v := range msg.Actor.Attributes {
		attributes[k] = v
	}
	var timestamp time.Time
	if msg.TimeNano != 0 {
		timestamp = time.Unix(0, msg.TimeNano)
	} else {
		timestamp = time.Unix(msg.Time, 0)
	}
	return DockerEvent{
		Type:            string(msg.Type),
		Action:          string(msg.Action),
		ActorID:         msg.Actor.ID,
		ActorAttributes: attributes,
		Timestamp:       timestamp.UTC(),
	}
}
