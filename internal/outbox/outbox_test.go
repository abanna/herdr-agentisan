package outbox_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/abanna/herdr-agentisan/internal/outbox"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type publish func(context.Context, bus.Event) (bus.Ack, error)

func (p publish) Publish(ctx context.Context, e bus.Event) (bus.Ack, error) { return p(ctx, e) }
func TestTransaction(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("create table source(id text primary key);" + outbox.Schema)
	require.NoError(t, err)
	now := time.Now()
	e := bus.Event{ID: "a", Subject: "x.y", Data: []byte{1}}
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec("insert into source values('a')")
	require.NoError(t, err)
	require.NoError(t, outbox.Enqueue(ctx, tx, e, now))
	require.NoError(t, tx.Rollback())
	var n int
	require.NoError(t, db.QueryRow("select (select count(*) from source)+(select count(*) from outbox)").Scan(&n))
	require.Zero(t, n)
	tx, err = db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec("insert into source values('a')")
	require.NoError(t, err)
	require.NoError(t, outbox.Enqueue(ctx, tx, e, now))
	require.NoError(t, tx.Commit())
	boom := errors.New("not available")
	bad := publish(func(_ context.Context, got bus.Event) (bus.Ack, error) {
		require.Equal(t, e, got)
		return bus.Ack{}, boom
	})
	for i := range 5 {
		r, err := outbox.Relay(ctx, db, bad, now)
		require.ErrorIs(t, err, boom)
		require.Equal(t, i == 4, r.Parked)
		r, err = outbox.Relay(ctx, db, bad, now)
		require.NoError(t, err)
		require.Empty(t, r.ID)
		now = now.Add(time.Second << i)
	}
	backlog, err := outbox.Inspect(ctx, db, now)
	require.NoError(t, err)
	require.Equal(t, outbox.Backlog{Parked: 1, OldestParked: 31 * time.Second}, backlog)
	tx, err = db.Begin()
	require.NoError(t, err)
	n, err = outbox.Repair(ctx, tx, []bus.Event{e}, now)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, outbox.Restart(ctx, tx, "a", now))
	require.NoError(t, tx.Commit())
	_, err = outbox.Relay(ctx, db, publish(func(context.Context, bus.Event) (bus.Ack, error) { return bus.Ack{Sequence: 1}, nil }), now)
	require.ErrorIs(t, err, outbox.ErrOutbox)
	r, err := outbox.Relay(ctx, db, publish(func(context.Context, bus.Event) (bus.Ack, error) { return bus.Ack{Sequence: 1, Created: now}, nil }), now.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, "a", r.ID)
}
