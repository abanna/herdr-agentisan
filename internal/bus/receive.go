package bus

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/trace"
)

// Result is explicit. The zero value and unrecognized values request retry.
type Result uint8

const (
	// Done is the sole successful outcome.
	Done Result = iota + 1
	// Retry requests another delivery.
	Retry
)

// Handler finishes the application work before returning Done.
type Handler func(context.Context, Event) (Result, error)

// Fail durably records the event ID and sequence before termination.
type Fail func(context.Context, string, uint64) error

// Stats counts outcomes since Open. Failed counts successful failure writes,
// including repeats after unsuccessful Term calls. Terminated counts successful Terms.
type Stats struct {
	Attempts, PublishErrors, Duplicates, Acked, Retries, Failed, FailureErrors, Terminated, SettlementErrors uint64
}

// Stats reads the counters without stopping delivery.
func (b *Bus) Stats() Stats {
	return Stats{b.attempts.Load(), b.errors.Load(), b.duplicates.Load(), b.acked.Load(), b.retries.Load(), b.failed.Load(), b.failureErrors.Load(), b.terminated.Load(), b.settlementErrors.Load()}
}

type settlement interface {
	DoubleAck(context.Context) error
	NakWithDelay(time.Duration) error
	Term() error
}

type delivery struct {
	settlement
	id                string
	attempt, sequence uint64
}

// Receive pulls once. Call serially. A caller can stop between deliveries.
func (b *Bus) Receive(ctx context.Context, handle Handler, fail Fail) error {
	if handle == nil || fail == nil {
		return fmt.Errorf("%w: missing callback", ErrBus)
	}
	pull, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	msg, err := b.reader.Next(jetstream.FetchContext(pull))
	if err != nil {
		return fmt.Errorf("%w: pull: %w", ErrBus, err)
	}
	meta, err := msg.Metadata()
	if err != nil {
		return errors.Join(fmt.Errorf("%w: metadata: %w", ErrBus, err), b.retry(msg, time.Second))
	}
	h := msg.Headers()
	e := Event{ID: h.Get(jetstream.MsgIDHeader), Subject: msg.Subject(), Data: msg.Data(), Traceparent: h.Get("traceparent")}
	d := delivery{msg, e.ID, meta.NumDelivered, meta.Sequence.Stream}
	// An untraced event must not inherit the reader's span.
	ctx = extract(trace.ContextWithSpanContext(ctx, trace.SpanContext{}), e.Traceparent)
	var result Result
	if e.Valid() && d.attempt <= 10 {
		result, err = invoke(ctx, handle, e)
	}
	return b.settle(ctx, d, result, err, fail)
}

func invoke(ctx context.Context, h Handler, e Event) (r Result, err error) {
	defer func() {
		if recover() != nil {
			r = Retry
			err = fmt.Errorf("%w: handler panic", ErrBus)
		}
	}()
	return h(ctx, e)
}

func (b *Bus) settle(ctx context.Context, d delivery, r Result, workErr error, fail Fail) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	switch {
	case r == Done && workErr == nil:
		return b.checked(d.DoubleAck(ctx), &b.acked)
	case d.attempt >= 10:
		if err := fail(ctx, d.id, d.sequence); err != nil {
			b.failureErrors.Add(1)
			return errors.Join(fmt.Errorf("%w: record failure: %w", ErrBus, err), b.retry(d, time.Minute))
		}
		b.failed.Add(1)
		return b.checked(d.Term(), &b.terminated)
	default:
		return b.retry(d, min(time.Minute, time.Second<<min(d.attempt-1, 6)))
	}
}

func (b *Bus) retry(msg settlement, delay time.Duration) error {
	return b.checked(msg.NakWithDelay(delay), &b.retries)
}

func (b *Bus) checked(err error, count *atomic.Uint64) error {
	if err != nil {
		b.settlementErrors.Add(1)
		return fmt.Errorf("%w: settle: %w", ErrBus, err)
	}
	count.Add(1)
	return nil
}
