package bus_test

import (
	"testing"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/stretchr/testify/require"
)

func TestRetained(t *testing.T) {
	ctx := t.Context()
	cfg := bus.Config{Dir: t.TempDir(), Stream: "TEST", Filter: "test.*", Durable: "reader"}
	b, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	e := bus.Event{ID: "one", Subject: "test.x", Data: []byte("data")}
	a, err := b.Publish(ctx, e)
	require.NoError(t, err)
	require.NotZero(t, a.Created)
	check := func(reader *bus.Bus, event bus.Event, receipt bus.Ack, want bool) {
		t.Helper()
		ok, err := reader.Retained(ctx, event, receipt)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	check(b, e, a, true)
	missing := a
	missing.Sequence++
	check(b, e, missing, false)
	for _, change := range []func(*bus.Event){
		func(x *bus.Event) { x.ID = "other" },
		func(x *bus.Event) { x.Subject = "test.y" },
		func(x *bus.Event) { x.Data = nil },
		func(x *bus.Event) { x.Traceparent = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01" },
	} {
		other := e
		change(&other)
		check(b, other, a, false)
	}
	b.Close()
	_, err = b.Retained(ctx, e, a)
	require.ErrorIs(t, err, bus.ErrBus)
	cfg.Dir = t.TempDir()
	next, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer next.Close()
	second, err := next.Publish(ctx, e)
	require.NoError(t, err)
	require.Equal(t, a.Sequence, second.Sequence)
	check(next, e, a, false)
	check(next, e, second, true)
}
