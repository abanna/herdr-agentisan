package bus

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"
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

type counters struct {
	attempts, errors, duplicates, acked, retries, failed, settlementErrors atomic.Uint64
}

// Stats counts transport outcomes since Open.
type Stats struct {
	Attempts, PublishErrors, Duplicates, Acked, Retries, Failed, SettlementErrors uint64
}

// Stats reads the counters without stopping delivery.
func (b *Bus) Stats() Stats {
	c := &b.counters
	return Stats{c.attempts.Load(), c.errors.Load(), c.duplicates.Load(), c.acked.Load(), c.retries.Load(), c.failed.Load(), c.settlementErrors.Load()}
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
	var result Result
	if e.Valid() && d.attempt <= 10 {
		result, err = invoke(extract(ctx, e.Traceparent), handle, e)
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
		return b.checked(d.DoubleAck(ctx), &b.counters.acked)
	case d.attempt >= 10:
		if err := fail(ctx, d.id, d.sequence); err != nil {
			return errors.Join(fmt.Errorf("%w: record failure: %w", ErrBus, err), b.retry(d, time.Minute))
		}
		return b.checked(d.Term(), &b.counters.failed)
	default:
		return b.retry(d, min(time.Minute, time.Second<<min(d.attempt-1, 6)))
	}
}

func (b *Bus) retry(msg settlement, delay time.Duration) error {
	return b.checked(msg.NakWithDelay(delay), &b.counters.retries)
}

func (b *Bus) checked(err error, count *atomic.Uint64) error {
	if err != nil {
		b.counters.settlementErrors.Add(1)
		return fmt.Errorf("%w: settle: %w", ErrBus, err)
	}
	count.Add(1)
	return nil
}
