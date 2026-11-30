package stream

import (
	"context"

	"github.com/aftery/dockertui/internal/dockerx"
)

const eventChanCap = 64

// Event represents a Docker event, a subscription error, or normal stream EOF.
type Event struct {
	Event dockerx.DockerEvent
	Err   error
	EOF   bool
}

// StartEventStream merges the Docker event and error channels onto a buffered
// output. Cancelling the returned CancelFunc (or the parent) closes the output
// without emitting a synthetic error or EOF.
func StartEventStream(ctx context.Context, cli dockerx.Client) (<-chan Event, context.CancelFunc) {
	streamCtx, cancel := context.WithCancel(ctx)
	out := make(chan Event, eventChanCap)
	go runEventStream(streamCtx, cli, out)
	return out, cancel
}

func runEventStream(ctx context.Context, cli dockerx.Client, out chan<- Event) {
	defer close(out)

	events, errs, err := cli.Events(ctx)
	if err != nil {
		if ctx.Err() == nil {
			sendEvent(ctx, out, Event{Err: err})
		}
		return
	}
	eventsOpen, errsOpen := events != nil, errs != nil
	for eventsOpen || errsOpen {
		// Prefer cancellation over any ready send so a cancelled stream never
		// emits new events just because both select cases were runnable.
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				eventsOpen = false
				events = nil
				continue
			}
			if !sendEvent(ctx, out, Event{Event: event}) {
				return
			}
		case err, ok := <-errs:
			if !ok {
				errsOpen = false
				errs = nil
				continue
			}
			if err != nil && !sendEvent(ctx, out, Event{Err: err}) {
				return
			}
		}
	}
	sendEvent(ctx, out, Event{EOF: true})
}

func sendEvent(ctx context.Context, out chan<- Event, event Event) bool {
	select {
	case out <- event:
		return true
	case <-ctx.Done():
		return false
	}
}
