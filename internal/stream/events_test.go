package stream

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"sync"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func eventTestChannels() (chan dockerx.DockerEvent, chan error) {
	return make(chan dockerx.DockerEvent, 8), make(chan error, 8)
}

func receiveEvent(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case event, ok := <-ch:
		require.True(t, ok, "event stream closed unexpectedly")
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream event")
		return Event{}
	}
}

func requireClosed(t *testing.T, ch <-chan Event) {
	t.Helper()
	select {
	case event, ok := <-ch:
		require.False(t, ok, "unexpected event after close: %+v", event)
	case <-time.After(2 * time.Second):
		t.Fatal("event stream did not close")
	}
}

func TestStartEventStreamOrderedEventsAndEOF(t *testing.T) {
	events, errs := eventTestChannels()
	want := []dockerx.DockerEvent{
		{Type: "container", Action: "start", ActorID: "c1", Timestamp: time.Unix(1, 0)},
		{Type: "container", Action: "die", ActorID: "c2", Timestamp: time.Unix(2, 0)},
	}
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return events, errs, nil
	}}

	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()
	assert.Equal(t, eventChanCap, cap(ch))
	for _, event := range want {
		events <- event
	}
	close(events)
	close(errs)

	got := make([]dockerx.DockerEvent, 0, len(want))
	for {
		event := receiveEvent(t, ch)
		if event.EOF {
			require.NoError(t, event.Err)
			break
		}
		require.NoError(t, event.Err)
		got = append(got, event.Event)
	}
	assert.Equal(t, want, got)
	requireClosed(t, ch)
}

func TestStartEventStreamErrorChannelCloseEmitsEOF(t *testing.T) {
	events, errs := eventTestChannels()
	close(errs)
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return events, errs, nil
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()

	event := dockerx.DockerEvent{Type: "network", Action: "connect", ActorID: "n1"}
	events <- event
	got := receiveEvent(t, ch)
	require.NoError(t, got.Err)
	assert.Equal(t, event, got.Event)
	assert.False(t, got.EOF)
	close(events)
	terminal := receiveEvent(t, ch)
	assert.True(t, terminal.EOF)
	assert.False(t, errors.Is(terminal.Err, context.Canceled))
	requireClosed(t, ch)
}

func TestStartEventStreamSurfacesSourceError(t *testing.T) {
	wantErr := errors.New("subscription failed")
	events, errs := eventTestChannels()
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return events, errs, nil
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()

	errs <- wantErr
	event := receiveEvent(t, ch)
	require.ErrorIs(t, event.Err, wantErr)
	assert.False(t, event.EOF)
	close(events)
	close(errs)
	assert.True(t, receiveEvent(t, ch).EOF)
	requireClosed(t, ch)
}

func TestStartEventStreamSubscribeError(t *testing.T) {
	wantErr := errors.New("cannot subscribe")
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return nil, nil, wantErr
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()
	event := receiveEvent(t, ch)
	require.ErrorIs(t, event.Err, wantErr)
	assert.False(t, event.EOF)
	requireClosed(t, ch)
}

func TestStartEventStreamCancelNoGoroutineLeak(t *testing.T) {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	cli := &fakeDockerClient{eventsFn: func(ctx context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		events := make(chan dockerx.DockerEvent)
		errs := make(chan error)
		go func() {
			<-ctx.Done()
			close(events)
			close(errs)
		}()
		return events, errs, nil
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	cancel()
	requireClosed(t, ch)

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.NumGoroutine() > baseline {
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
		t.Fatalf("goroutines leaked after event cancellation: got=%d baseline=%d", runtime.NumGoroutine(), baseline)
	}
}

func TestStartEventStreamCancelWithFullOutput(t *testing.T) {
	events, errs := eventTestChannels()
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return events, errs, nil
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case events <- dockerx.DockerEvent{ActorID: "flood"}:
			case <-stop:
				return
			}
		}
	}()
	defer func() { close(stop); wg.Wait() }()

	time.Sleep(30 * time.Millisecond)
	cancel()

	// Events already buffered before cancellation are still deliverable; what
	// matters is that the stream terminates and stops producing new ones.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("event stream did not close after cancel")
		}
	}
}

func TestStartEventStreamConcurrentConsumers(t *testing.T) {
	events, errs := eventTestChannels()
	cli := &fakeDockerClient{eventsFn: func(context.Context) (<-chan dockerx.DockerEvent, <-chan error, error) {
		return events, errs, nil
	}}
	ch, cancel := StartEventStream(context.Background(), cli)
	defer cancel()

	const count = 200
	go func() {
		for i := range count {
			events <- dockerx.DockerEvent{ActorID: fmt.Sprint(i)}
		}
		close(events)
		close(errs)
	}()
	seen := map[string]bool{}
	for event := range ch {
		require.NoError(t, event.Err)
		if event.EOF {
			continue
		}
		seen[event.Event.ActorID] = true
	}
	assert.Len(t, seen, count)
}
