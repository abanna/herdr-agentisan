// Package bus owns a private JetStream server, a stream and one durable reader.
package bus

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/propagation"
)

// ErrBus identifies a transport or configuration failure.
var ErrBus = errors.New("event transport")

// Config names a private absolute directory and the stream's sole pull reader.
// Zero MaxBytes and Window select 64 MiB and two minutes.
type Config struct {
	Dir, Stream, Filter, Durable string
	MaxBytes                     int64
	Window                       time.Duration
	AckWait                      time.Duration
	SyncAlways                   bool
}

// Event is immutable across retries. Traceparent is optional.
type Event struct {
	ID, Subject, Traceparent string
	Data                     []byte
}

// Ack is evidence of acceptance by the configured stream.
type Ack struct {
	Created   time.Time
	Sequence  uint64
	Duplicate bool
}

// Publisher waits for the broker's answer.
type Publisher interface {
	Publish(context.Context, Event) (Ack, error)
}

// Bus owns all resources. Stop publishers and the reader before Close.
type Bus struct {
	srv    *server.Server
	conn   *nats.Conn
	js     jetstream.JetStream
	reader jetstream.Consumer
	stream jetstream.Stream
	once   sync.Once

	attempts, errors, duplicates, acked, retries        atomic.Uint64
	failed, failureErrors, terminated, settlementErrors atomic.Uint64
}

const deadline = 3 * time.Second

// Open sets up file-backed storage without client, cluster or monitor ports.
func Open(ctx context.Context, c Config) (*Bus, error) {
	c.AckWait = cmp.Or(c.AckWait, 30*time.Second)
	c.MaxBytes = cmp.Or(c.MaxBytes, 64<<20)
	c.Window = cmp.Or(c.Window, 2*time.Minute)
	if c.AckWait < 0 || !filepath.IsAbs(c.Dir) || c.Dir == "/" || c.Stream == "" || c.Durable == "" || c.Filter == "" || c.MaxBytes <= 0 || c.MaxBytes > 128<<20 || c.Window < 0 || c.Window > 24*time.Hour {
		return nil, fmt.Errorf("%w: invalid configuration", ErrBus)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: start: %w", ErrBus, err)
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: directory: %w", ErrBus, err)
	}
	s, err := server.NewServer(&server.Options{
		NoLog: true, NoSigs: true, DontListen: true, JetStream: true, SyncAlways: c.SyncAlways, StoreDir: c.Dir,
		JetStreamMaxStore: 128 << 20, JetStreamMaxMemory: 32 << 20,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: server: %w", ErrBus, err)
	}
	b := &Bus{srv: s}
	go s.Start()
	if !s.ReadyForConnections(deadline) {
		b.Close()
		return nil, fmt.Errorf("%w: readiness", ErrBus)
	}
	if err = b.connect(ctx, c); err != nil {
		b.Close()
		return nil, fmt.Errorf("%w: setup: %w", ErrBus, err)
	}
	return b, nil
}

func (b *Bus) connect(ctx context.Context, c Config) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	var err error
	b.conn, err = nats.Connect("", nats.InProcessServer(b.srv), nats.NoReconnect(), nats.Timeout(deadline))
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	b.js, err = jetstream.New(b.conn)
	if err != nil {
		return fmt.Errorf("jetstream: %w", err)
	}
	b.stream, err = b.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name: c.Stream, Subjects: []string{c.Filter}, Storage: jetstream.FileStorage,
		Replicas: 1, Retention: jetstream.LimitsPolicy, MaxAge: 24 * time.Hour, MaxBytes: c.MaxBytes,
		Discard: jetstream.DiscardNew, Duplicates: c.Window,
	})
	if err != nil {
		return fmt.Errorf("stream: %w", err)
	}
	b.reader, err = b.stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable: c.Durable, FilterSubject: c.Filter, DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy: jetstream.AckExplicitPolicy, AckWait: c.AckWait, MaxAckPending: 1, MaxDeliver: -1,
	})
	if err != nil {
		return fmt.Errorf("durable: %w", err)
	}
	return nil
}

// Close releases the connection and embedded server once.
func (b *Bus) Close() {
	b.once.Do(func() {
		if b.conn != nil {
			b.conn.Close()
		}
		b.srv.Shutdown()
		b.srv.WaitForShutdown()
	})
}

// Parent captures just the W3C parent, excluding baggage and vendor state.
func Parent(ctx context.Context) string {
	h := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, h)
	return h.Get("traceparent")
}

func extract(ctx context.Context, parent string) context.Context {
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": parent})
}

// Valid checks header safety before storage or publication.
func (e Event) Valid() bool {
	return e.ID != "" && e.Subject != "" && !strings.ContainsAny(e.ID+e.Subject, " \t\r\n*>") &&
		(e.Traceparent == "" || Parent(extract(context.Background(), e.Traceparent)) == e.Traceparent)
}

// Publish disables client retries. The caller owns the retry budget.
func (b *Bus) Publish(ctx context.Context, e Event) (Ack, error) {
	b.attempts.Add(1)
	if !e.Valid() {
		b.errors.Add(1)
		return Ack{}, fmt.Errorf("%w: invalid event", ErrBus)
	}
	msg := nats.NewMsg(e.Subject)
	msg.Header.Set(jetstream.MsgIDHeader, e.ID)
	if e.Traceparent != "" {
		msg.Header.Set("traceparent", e.Traceparent)
	}
	msg.Data = e.Data
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	a, err := b.js.PublishMsg(ctx, msg, jetstream.WithRetryAttempts(0))
	if err != nil {
		b.errors.Add(1)
		return Ack{}, fmt.Errorf("%w: publish: %w", ErrBus, err)
	}
	if a == nil || a.Stream != b.stream.CachedInfo().Config.Name || a.Sequence == 0 {
		b.errors.Add(1)
		return Ack{}, fmt.Errorf("%w: unconfirmed publish", ErrBus)
	}
	if a.Duplicate {
		b.duplicates.Add(1)
	}
	return Ack{Created: b.stream.CachedInfo().Created, Sequence: a.Sequence, Duplicate: a.Duplicate}, nil
}

// Retained checks a published receipt against this instance's private stream.
// A new store can reuse a sequence. An older snapshot can even reuse the
// stream creation time. Check the complete event as well as the position.
// An unavailable broker returns an error, never evidence of a missing event.
func (b *Bus) Retained(ctx context.Context, e Event, a Ack) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	info, err := b.stream.Info(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: stream info: %w", ErrBus, err)
	}
	if !info.Created.Equal(a.Created) || a.Sequence == 0 || a.Sequence > info.State.LastSeq {
		return false, nil
	}
	m, err := b.stream.GetMsg(ctx, a.Sequence)
	if errors.Is(err, jetstream.ErrMsgNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: receipt lookup: %w", ErrBus, err)
	}
	return m.Sequence == a.Sequence && m.Subject == e.Subject && m.Header.Get(jetstream.MsgIDHeader) == e.ID &&
		m.Header.Get("traceparent") == e.Traceparent && bytes.Equal(m.Data, e.Data), nil
}
