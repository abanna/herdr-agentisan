package outbox_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/abanna/herdr-agentisan/internal/outbox"
	"github.com/stretchr/testify/require"
)

func TestRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "app.db"))
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(outbox.Schema + "CREATE TABLE source(id TEXT PRIMARY KEY); CREATE TABLE effects(id TEXT PRIMARY KEY)")
	require.NoError(t, err)
	cfg := bus.Config{Dir: filepath.Join(root, "store"), Stream: "TEST", Filter: "test.*", Durable: "mail"}
	open := func(reader string) *bus.Bus {
		cfg.Durable = reader
		b, err := bus.Open(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(b.Close)
		return b
	}
	now := time.Now()
	enqueue := func(id string) {
		tx, err := db.Begin()
		require.NoError(t, err)
		_, err = tx.Exec("INSERT INTO source VALUES (?)", id)
		require.NoError(t, err)
		require.NoError(t, outbox.Enqueue(ctx, tx, bus.Event{ID: id, Subject: "test.x", Data: []byte(id)}, now))
		require.NoError(t, tx.Commit())
	}
	count := func(q string, want int) {
		var n int
		require.NoError(t, db.QueryRow(q).Scan(&n))
		require.Equal(t, want, n)
	}
	drain := func(b *bus.Bus, n int) {
		for range n {
			r, err := outbox.Relay(ctx, db, b, now)
			require.NoError(t, err)
			require.NotEmpty(t, r.ID)
		}
		r, err := outbox.Relay(ctx, db, b, now)
		require.NoError(t, err)
		require.Empty(t, r.ID)
	}
	downstream := func(n int) {
		b := open("dashboard")
		defer b.Close()
		for range n {
			require.NoError(t, b.Receive(ctx, func(ctx context.Context, e bus.Event) (bus.Result, error) {
				require.Equal(t, e.ID, string(e.Data))
				_, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO effects VALUES (?)", e.ID)
				return bus.Done, err
			}, unexpected))
		}
	}
	scan := func(b *bus.Bus, checked, requeued, expired int) {
		t.Helper()
		s, err := outbox.Reconcile(ctx, db, b, now)
		require.NoError(t, err)
		require.Equal(t, outbox.Sweep{Checked: checked, Requeued: requeued, Expired: expired}, s)
	}
	enqueue("one")
	b := open("mail")
	drain(b, 1)
	scan(b, 1, 0, 0)
	b.Close()
	downstream(1)
	backup := filepath.Join(root, "older")
	require.NoError(t, os.CopyFS(backup, os.DirFS(cfg.Dir)))
	enqueue("two")
	b = open("mail")
	drain(b, 1)
	b.Close()
	_, err = outbox.Reconcile(ctx, db, b, now)
	require.ErrorIs(t, err, bus.ErrBus)
	enqueue("three")
	require.NoError(t, os.Rename(cfg.Dir, cfg.Dir+".off"))
	require.NoError(t, os.Rename(backup, cfg.Dir))
	b = open("mail")
	scan(b, 2, 1, 0)
	scan(b, 1, 0, 0)
	drain(b, 2)
	b.Close()
	downstream(2)
	count("SELECT count(*) FROM effects", 3)
	for _, suffix := range []string{".gone", ".again"} {
		require.NoError(t, os.Rename(cfg.Dir, cfg.Dir+suffix))
		count("SELECT count(*) FROM source", 3)
		now = now.Add(time.Hour)
		b = open("mail")
		scan(b, 3, 3, 0)
		drain(b, 3)
		scan(b, 3, 0, 0)
		b.Close()
		downstream(3)
		count("SELECT count(*) FROM effects", 3)
	}
	now = now.Add(22 * time.Hour)
	b = open("mail")
	scan(b, 0, 0, 3)
	count("SELECT count(*) FROM outbox", 0)
	scan(b, 0, 0, 3)
	count("SELECT count(*) FROM source", 3)
}

type missing struct{}

func (missing) Retained(context.Context, bus.Event, bus.Ack) (bool, error) { return false, nil }

func TestReplayPages(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(outbox.Schema)
	require.NoError(t, err)
	now := time.Now()
	tx, err := db.Begin()
	require.NoError(t, err)
	for i := range 65 {
		require.NoError(t, outbox.Enqueue(ctx, tx, bus.Event{ID: fmt.Sprint(i), Subject: "x", Data: []byte{1}}, now))
	}
	require.NoError(t, tx.Commit())
	p := publish(func(context.Context, bus.Event) (bus.Ack, error) {
		return bus.Ack{Created: now, Sequence: ^uint64(0), Duplicate: true}, nil
	})
	for range 65 {
		_, err = outbox.Relay(ctx, db, p, now)
		require.NoError(t, err)
	}
	s, err := outbox.Reconcile(ctx, db, missing{}, now)
	require.NoError(t, err)
	require.Equal(t, outbox.Sweep{Checked: 65, Requeued: 65}, s)
	for _, d := range []time.Duration{0, 2*time.Minute - time.Nanosecond, 2 * time.Minute} {
		backlog, err := outbox.Inspect(ctx, db, now.Add(d))
		require.NoError(t, err)
		if d < 2*time.Minute {
			require.Zero(t, backlog.Due)
		} else {
			require.Equal(t, 65, backlog.Due)
		}
	}
	require.NoError(t, db.Close())
	_, err = outbox.Reconcile(ctx, db, missing{}, now)
	require.ErrorIs(t, err, outbox.ErrOutbox)
}
