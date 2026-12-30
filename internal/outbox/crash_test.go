//go:build linux

package outbox_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/abanna/herdr-agentisan/internal/outbox"
)

// A separate test process owns both connections. A marker and wait status
// distinguish the requested kill from setup failures or a test timeout.
func TestCrash(t *testing.T) {
	if dir := os.Getenv("TEST_OUTBOX_CHILD"); dir != "" {
		crashChild(t, dir, os.Getenv("TEST_OUTBOX_PHASE"))
		return
	}
	for _, phase := range []string{"committed", "published", "handled", "acked"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrash$")
			cmd.Env = append(os.Environ(), "TEST_OUTBOX_CHILD="+dir, "TEST_OUTBOX_PHASE="+phase)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, string(output))
			require.Equal(t, syscall.SIGKILL, exit.Sys().(syscall.WaitStatus).Signal(), string(output))
			require.Contains(t, string(output), "boundary "+phase)
			db, b := crashState(t, dir)
			var marked int
			require.NoError(t, db.QueryRow("SELECT published IS NOT NULL FROM outbox WHERE id='e'").Scan(&marked))
			ctx := t.Context()
			if phase == "committed" || phase == "published" {
				require.Zero(t, marked)
				r, err := outbox.Relay(ctx, db, b, time.Now())
				require.NoError(t, err)
				require.Equal(t, "e", r.ID)
			} else {
				require.Equal(t, 1, marked)
			}
			var id string
			require.NoError(t, db.QueryRow("SELECT id FROM source").Scan(&id))
			require.Equal(t, "e", id)
			if phase == "acked" {
				// A later hint must not get stuck behind an already settled one.
				_, err = b.Publish(ctx, bus.Event{ID: "next", Subject: "test.x", Data: []byte{2}})
				require.NoError(t, err)
				id = "next"
			}
			// Even after DoubleAck, the consumer position may still be
			// awaiting a disk write when killed. The business effect must
			// be idempotent and the next event must remain reachable.
			var got string
			read := func(ctx context.Context, e bus.Event) (bus.Result, error) {
				got = e.ID
				_, err := db.ExecContext(ctx, "UPDATE source SET applied=applied+1 WHERE id=? AND applied=0", e.ID)
				return bus.Done, err
			}
			require.NoError(t, b.Receive(ctx, read, unexpected))
			if phase == "acked" && got == "e" {
				t.Log("replay after confirmed ACK")
				require.NoError(t, b.Receive(ctx, read, unexpected))
			}
			var applied int
			require.NoError(t, db.QueryRow("SELECT applied FROM source WHERE id='e'").Scan(&applied))
			require.Equal(t, 1, applied)
			require.Equal(t, id, got)
		})
	}
}

func unexpected(context.Context, string, uint64) error {
	return errors.New("unexpected terminal failure")
}

func crashState(t *testing.T, dir string) (*sql.DB, *bus.Bus) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	b, err := bus.Open(t.Context(), bus.Config{Dir: filepath.Join(dir, "broker"), Stream: "TEST", Filter: "test.*", Durable: "read", AckWait: 250 * time.Millisecond, SyncAlways: true})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	return db, b
}

func crashChild(t *testing.T, dir, phase string) {
	kill := func(here string) {
		if here == phase {
			fmt.Fprintln(os.Stderr, "boundary", here)
			require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGKILL))
		}
	}
	db, b := crashState(t, dir)
	ctx := t.Context()
	_, err := db.Exec("CREATE TABLE source(id TEXT PRIMARY KEY, applied INTEGER DEFAULT 0);" + outbox.Schema)
	require.NoError(t, err)
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec("INSERT INTO source(id) VALUES ('e')")
	require.NoError(t, err)
	e := bus.Event{ID: "e", Subject: "test.x", Data: []byte{1}}
	require.NoError(t, outbox.Enqueue(ctx, tx, e, time.Now()))
	require.NoError(t, tx.Commit())
	kill("committed")
	p := publish(func(ctx context.Context, e bus.Event) (bus.Ack, error) {
		a, err := b.Publish(ctx, e)
		require.NoError(t, err)
		kill("published")
		return a, err
	})
	_, err = outbox.Relay(ctx, db, p, time.Now())
	require.NoError(t, err)
	err = b.Receive(ctx, func(_ context.Context, got bus.Event) (bus.Result, error) {
		require.Equal(t, e, got)
		_, err := db.Exec("UPDATE source SET applied=applied+1 WHERE id=? AND applied=0", got.ID)
		require.NoError(t, err)
		kill("handled")
		return bus.Done, nil
	}, unexpected)
	require.NoError(t, err)
	kill("acked")
	t.Fatal("missing crash")
}
