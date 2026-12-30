package bus_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

func TestDurable(t *testing.T) {
	cfg := bus.Config{Dir: filepath.Join(t.TempDir(), "js"), Stream: "TEST", Filter: "test.*", Durable: "read"}
	ctx := t.Context()
	b, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	e := bus.Event{Subject: "test.first", ID: "one", Data: []byte("short"), Traceparent: bus.Parent(trace.ContextWithSpanContext(ctx, parent))}
	a, err := b.Publish(ctx, e)
	require.NoError(t, err)
	require.False(t, a.Duplicate)
	d, err := b.Publish(ctx, e)
	require.NoError(t, err)
	require.True(t, d.Duplicate)
	require.Equal(t, a.Sequence, d.Sequence)
	require.EqualValues(t, 1, b.Stats().Duplicates)
	b.Close()
	b, err = bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	fail := func(context.Context, string, uint64) error { t.Fatal("unexpected failure"); return nil }
	read := func(ctx context.Context, got bus.Event) (bus.Result, error) {
		require.Equal(t, e, got)
		require.Equal(t, parent.TraceID(), trace.SpanContextFromContext(ctx).TraceID())
		return bus.Done, nil
	}
	require.NoError(t, b.Receive(ctx, read, fail))
	require.EqualValues(t, 1, b.Stats().Acked)
}

type settlement struct {
	ack, nak, term int
	err            error
}

func (s *settlement) DoubleAck(context.Context) error    { s.ack++; return s.err }
func (s *settlement) NakWithDelay(d time.Duration) error { s.nak++; return s.err }
func (s *settlement) Term() error                        { s.term++; return s.err }

func TestSettlement(t *testing.T) {
	boom := errors.New("failed")
	for _, tc := range []struct {
		result         bus.Result
		err            error
		attempt        uint64
		storeErr       error
		ack, nak, term int
	}{
		{bus.Done, nil, 1, nil, 1, 0, 0},
		{bus.Done, boom, 1, nil, 0, 1, 0},
		{bus.Retry, nil, 1, nil, 0, 1, 0},
		{0, nil, 1, nil, 0, 1, 0},
		{77, nil, 9, nil, 0, 1, 0},
		{77, nil, 10, nil, 0, 0, 1},
		{0, nil, 11, boom, 0, 1, 0},
	} {
		for _, fault := range []error{nil, boom} {
			s := &settlement{err: fault}
			b := new(bus.Bus)
			called := false
			err := b.TestSettle(t.Context(), s, tc.attempt, tc.result, tc.err, func(context.Context, string, uint64) error {
				called = true
				require.Zero(t, s.term)
				return tc.storeErr
			})
			require.Equal(t, tc.attempt >= 10, called)
			require.Equal(t, called && tc.storeErr == nil, b.Stats().Failed == 1, "persisted before Term")
			require.Equal(t, []int{tc.ack, tc.nak, tc.term}, []int{s.ack, s.nak, s.term})
			require.Equal(t, tc.storeErr != nil, b.Stats().FailureErrors == 1)
			require.Equal(t, tc.term == 1 && fault == nil, b.Stats().Terminated == 1)
			if fault != nil {
				require.ErrorIs(t, err, boom)
				require.EqualValues(t, 1, b.Stats().SettlementErrors)
			} else {
				require.Zero(t, b.Stats().SettlementErrors)
			}
			if tc.storeErr != nil {
				require.ErrorIs(t, err, boom)
			}
		}
	}
}

func TestUnavailable(t *testing.T) {
	ctx := t.Context()
	cfg := bus.Config{Dir: t.TempDir(), Stream: "EVENTS", Filter: "tests.*", Durable: "reader"}
	for _, dir := range []string{"", "relative", "/"} {
		bad := cfg
		bad.Dir = dir
		_, err := bus.Open(ctx, bad)
		require.ErrorIs(t, err, bus.ErrBus)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := bus.Open(cancelled, cfg)
	require.ErrorIs(t, err, context.Canceled)
	file := filepath.Join(cfg.Dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	bad := cfg
	bad.Dir = file
	_, err = bus.Open(ctx, bad)
	require.ErrorIs(t, err, bus.ErrBus)
	cfg.MaxBytes = 4096
	b, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	for _, bad := range []bus.Event{{}, {Subject: "tests.*", ID: "id"}, {Subject: "tests.a", ID: "id\r\nX"}, {Subject: "tests.a", ID: "id", Traceparent: "bogus"}} {
		_, err = b.Publish(ctx, bad)
		require.ErrorIs(t, err, bus.ErrBus)
	}
	_, err = b.Publish(ctx, bus.Event{ID: "one", Subject: "tests.a", Data: make([]byte, 8192)})
	require.ErrorIs(t, err, bus.ErrBus)
	require.Equal(t, bus.Stats{Attempts: 5, PublishErrors: 5}, b.Stats())
	b.Close()
	_, err = b.Publish(ctx, bus.Event{ID: "two", Subject: "tests.b"})
	require.ErrorIs(t, err, bus.ErrBus)
}

func TestRetry(t *testing.T) {
	ctx := t.Context()
	cfg := bus.Config{Dir: t.TempDir(), Stream: "EVENTS", Filter: "tests.*", Durable: "reader"}
	b, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	_, err = b.Publish(ctx, bus.Event{ID: "event", Subject: "tests.a"})
	require.NoError(t, err)
	fail := func(context.Context, string, uint64) error { t.Fatal("unexpected failure"); return nil }
	require.NoError(t, b.Receive(ctx, func(context.Context, bus.Event) (bus.Result, error) { panic("no text") }, fail))
	require.EqualValues(t, 1, b.Stats().Retries)
	require.Zero(t, b.Stats().Acked)
	pull := trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}}))
	require.NoError(t, b.Receive(pull, func(ctx context.Context, e bus.Event) (bus.Result, error) {
		require.False(t, trace.SpanContextFromContext(ctx).IsValid(), "no producer span")
		require.Equal(t, "event", e.ID)
		return bus.Done, nil
	}, fail))
	require.EqualValues(t, 1, b.Stats().Acked)
}
