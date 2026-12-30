//go:build linux

package outbox_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/abanna/herdr-agentisan/internal/mailready"
	"github.com/abanna/herdr-agentisan/internal/outbox"
	"github.com/stretchr/testify/require"
)

func TestStorage(t *testing.T) {
	for _, fault := range []string{"stopped", "removed", "truncated", "readonly", "full", "reply"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			cfg := mailready.Config(filepath.Join(root, "js"))
			db, err := sql.Open("sqlite", filepath.Join(root, "source.db"))
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(outbox.Schema + "CREATE TABLE source(id TEXT PRIMARY KEY,body TEXT)")
			require.NoError(t, err)
			if fault == "full" {
				cfg.MaxBytes = 4096
			}
			b, err := bus.Open(ctx, cfg)
			require.NoError(t, err)
			defer b.Close()
			ref := mailready.Ref{EventID: "event", Project: "p", Worker: "worker", Message: "one"}
			e, err := mailready.Encode(ctx, ref)
			require.NoError(t, err)
			now := time.Now()
			tx, err := db.Begin()
			require.NoError(t, err)
			const marker = "private body never published"
			_, err = tx.Exec("INSERT INTO source VALUES('one',?)", marker)
			require.NoError(t, err)
			require.NoError(t, outbox.Enqueue(ctx, tx, e, now))
			require.NoError(t, tx.Commit())
			switch fault {
			case "reply":
				lost := errors.New("lost reply")
				p := publish(func(ctx context.Context, e bus.Event) (bus.Ack, error) {
					_, err := b.Publish(ctx, e)
					require.NoError(t, err)
					return bus.Ack{}, lost
				})
				_, err = outbox.Relay(ctx, db, p, now)
				require.ErrorIs(t, err, lost)
				status, err := outbox.Inspect(ctx, db, now.Add(time.Second))
				require.NoError(t, err)
				require.Equal(t, 1, status.Due)
				_, err = outbox.Relay(ctx, db, b, now.Add(time.Second))
				require.NoError(t, err)
				require.EqualValues(t, 1, b.Stats().Duplicates)
			case "stopped", "full":
				if fault == "stopped" {
					b.Close()
				} else {
					for i := range 200 {
						_, err = b.Publish(ctx, bus.Event{ID: fmt.Sprintf("fill%d", i), Subject: e.Subject, Data: e.Data})
						if err != nil {
							break
						}
					}
					require.ErrorIs(t, err, bus.ErrBus)
				}
				_, err = outbox.Relay(ctx, db, b, now)
				require.ErrorIs(t, err, bus.ErrBus)
			case "removed", "truncated", "readonly":
				_, err = outbox.Relay(ctx, db, b, now)
				require.NoError(t, err)
				b.Close()
				switch fault {
				case "removed":
					require.NoError(t, os.Rename(cfg.Dir, cfg.Dir+".gone"))
				case "truncated":
					count := 0
					require.NoError(t, filepath.WalkDir(cfg.Dir, func(path string, d fs.DirEntry, err error) error {
						if err != nil {
							return err
						}
						if strings.HasSuffix(path, ".blk") {
							count++
							return os.Truncate(path, 1)
						}
						return nil
					}))
					require.Positive(t, count)
				case "readonly":
					cfg.Dir = filepath.Join(root, "ro")
					require.NoError(t, os.Mkdir(cfg.Dir, 0o500))
					defer os.Chmod(cfg.Dir, 0o700)
				}
				next, openErr := bus.Open(ctx, cfg)
				if openErr == nil {
					next.Close()
				} else {
					require.ErrorIs(t, openErr, bus.ErrBus)
				}
				if fault == "readonly" && os.Geteuid() != 0 {
					require.ErrorIs(t, openErr, bus.ErrBus)
				}
				if fault == "removed" {
					require.NoError(t, openErr)
				}
			}
			var body string
			require.NoError(t, db.QueryRow("SELECT body FROM source WHERE id='one'").Scan(&body))
			require.Equal(t, marker, body, "the independent read works after any broker fault")
			b.Close()
			require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasPrefix(path, filepath.Join(root, "js")) {
					return nil
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				require.NotContains(t, string(raw), marker)
				return nil
			}))
		})
	}
}
