package outbox_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/abanna/herdr-agentisan/internal/mailready"
	"github.com/abanna/herdr-agentisan/internal/outbox"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

// The fixture represents the authoritative source. The test application,
// not the transport, owns eligibility, mailbox order and the timer fallback.
func TestReadAgain(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "app.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(outbox.Schema + `CREATE TABLE source (
 id TEXT PRIMARY KEY, generation INTEGER, target TEXT, ready INTEGER, body TEXT);
 INSERT INTO source VALUES ('first',0,'one',1,'marked text'),('second',0,'one',1,'another'),
 ('old',1,'one',1,'stale'),('retired',0,'two',0,'retired');`)
	require.NoError(t, err)
	pending := func() string {
		var id string
		require.NoError(t, db.QueryRow("SELECT id FROM source WHERE target='one' AND generation=0 AND ready ORDER BY rowid LIMIT 1").Scan(&id))
		return id
	}
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})
	var page []bus.Event
	for i, id := range []string{"second", "first", "old", "retired"} {
		w := "one"
		if id == "retired" {
			w = "two"
		}
		e, err := mailready.Encode(trace.ContextWithSpanContext(ctx, parent), mailready.Ref{EventID: fmt.Sprint(i), Project: "p", Worker: w, Message: id})
		require.NoError(t, err)
		page = append(page, e)
	}
	now := time.Now()
	for _, want := range []int{4, 0} {
		tx, err := db.Begin()
		require.NoError(t, err)
		n, err := outbox.Repair(ctx, tx, page, now)
		require.NoError(t, err)
		require.Equal(t, want, n)
		require.NoError(t, tx.Commit())
	}
	status, err := outbox.Inspect(ctx, db, now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 4, status.Due)
	require.Equal(t, time.Minute, status.OldestDue)
	require.Equal(t, "first", pending(), "SQL works with no broker")
	b, err := bus.Open(ctx, mailready.Config(t.TempDir()))
	require.NoError(t, err)
	defer b.Close()
	var signalled []string
	var seen []string
	read := func(ctx context.Context, e bus.Event) (bus.Result, error) {
		require.True(t, parent.WithRemote(true).Equal(trace.SpanContextFromContext(ctx)))
		r, err := mailready.Decode(e)
		if err != nil {
			return bus.Retry, err
		}
		seen = append(seen, r.Message)
		var eligible bool
		err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM source WHERE id=? AND target=? AND generation=? AND ready)", r.Message, r.Worker, r.Generation).Scan(&eligible)
		if err != nil {
			return bus.Retry, err
		}
		if eligible {
			signalled = append(signalled, pending())
		}
		return bus.Done, nil
	}
	for _, e := range page {
		r, err := outbox.Relay(ctx, db, b, now)
		require.NoError(t, err)
		require.Equal(t, e.ID, r.ID)
		require.NoError(t, b.Receive(ctx, read, func(context.Context, string, uint64) error { t.Fatal("failed"); return nil }))
	}
	require.Equal(t, []string{"second", "first", "old", "retired"}, seen)
	require.Equal(t, []string{"first", "first"}, signalled)
	require.Equal(t, "first", pending(), "a notification cannot release a record")
	status, err = outbox.Inspect(ctx, db, now)
	require.NoError(t, err)
	require.Zero(t, status)
}

func TestFailures(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(outbox.Schema)
	require.NoError(t, err)
	ctx := t.Context()
	now := time.Now()
	tx, err := db.Begin()
	require.NoError(t, err)
	for i := range 2 {
		require.NoError(t, outbox.Fail(ctx, tx, "a", 1, now.Add(time.Duration(i))))
	}
	require.ErrorIs(t, outbox.Restart(ctx, tx, "missing", now), outbox.ErrOutbox)
	require.ErrorIs(t, outbox.Enqueue(ctx, tx, bus.Event{}, now), outbox.ErrOutbox)
	require.NoError(t, tx.Commit())
	var first int64
	require.NoError(t, db.QueryRow("SELECT failed FROM failures").Scan(&first))
	require.Equal(t, now.UnixNano(), first)
	require.NoError(t, db.Close())
	_, err = outbox.Inspect(ctx, db, now)
	require.ErrorIs(t, err, outbox.ErrOutbox)
	_, err = outbox.Relay(ctx, db, nil, now)
	require.ErrorIs(t, err, outbox.ErrOutbox)
}
