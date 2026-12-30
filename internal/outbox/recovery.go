package outbox

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
)

// Receipts checks the actual retained event, including its stream identity.
type Receipts interface {
	Retained(context.Context, bus.Event, bus.Ack) (bool, error)
}

// Sweep reports this pass and the cumulative number of expired publications.
// A nonzero Expired means replay alone cannot guarantee a complete rebuild.
type Sweep struct{ Checked, Requeued, Expired int }

// Reconcile checks published events before the single relay owner drains due
// rows. Run on startup, reconnect and periodically. An error means the scan
// was incomplete. Retry from the beginning, even after partial progress.
func Reconcile(ctx context.Context, db *sql.DB, b Receipts, now time.Time) (Sweep, error) {
	var s Sweep
	if err := expire(ctx, db, now, &s); err != nil {
		return s, err
	}
	var after string
	for {
		page, err := receipts(ctx, db, after)
		if err != nil {
			return s, err
		}
		if len(page) == 0 {
			return s, nil
		}
		for _, r := range page {
			ok, err := b.Retained(ctx, r.event, r.ack)
			if err != nil {
				return s, fmt.Errorf("%w: verify receipt: %w", ErrOutbox, err)
			}
			s.Checked++
			after = r.event.ID
			if ok {
				continue
			}
			due := now
			if r.ack.Duplicate {
				// A deleted message can outlive its data in the duplicate cache.
				due = now.Add(2 * time.Minute)
			}
			if err := change(ctx, db, `UPDATE outbox SET published=NULL,attempts=0,due=?
    WHERE id=? AND published=? AND parked IS NULL`, due.UnixNano(), after, r.mark); err != nil {
				return s, err
			}
			s.Requeued++
		}
	}
}

type receipt struct {
	event bus.Event
	ack   bus.Ack
	mark  int64
}

// Close the SQL cursor before touching the broker, even for a one-connection pool.
func receipts(ctx context.Context, db *sql.DB, after string) ([]receipt, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,subject,data,parent,published,stream_created,sequence,duplicate
 FROM outbox WHERE published IS NOT NULL AND id>? ORDER BY id LIMIT 64`, after)
	if err != nil {
		return nil, fmt.Errorf("%w: receipts: %w", ErrOutbox, err)
	}
	defer rows.Close() //nolint:errcheck // read-only query, rows.Err reports iteration and close errors.
	var page []receipt
	for rows.Next() {
		var r receipt
		var created int64
		if err = rows.Scan(&r.event.ID, &r.event.Subject, &r.event.Data, &r.event.Traceparent, &r.mark, &created, &r.ack.Sequence, &r.ack.Duplicate); err != nil {
			return nil, fmt.Errorf("%w: read receipt: %w", ErrOutbox, err)
		}
		r.ack.Created = time.Unix(0, created)
		page = append(page, r)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: iterate receipts: %w", ErrOutbox, err)
	}
	return page, nil
}

// Never forget history without also advancing the durable warning.
func expire(ctx context.Context, db *sql.DB, now time.Time, s *Sweep) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: begin expiry: %w", ErrOutbox, err)
	}
	defer tx.Rollback() //nolint:errcheck // cleanup after failure or commit.
	if _, err = tx.ExecContext(ctx, "DELETE FROM outbox WHERE published IS NOT NULL AND first_mark<=?", now.Add(-24*time.Hour).UnixNano()); err != nil {
		return fmt.Errorf("%w: expire: %w", ErrOutbox, err)
	}
	if err = tx.QueryRowContext(ctx, "UPDATE replay_history SET expired=expired+changes() WHERE singleton=1 RETURNING expired").Scan(&s.Expired); err != nil {
		return fmt.Errorf("%w: record expiry: %w", ErrOutbox, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit expiry: %w", ErrOutbox, err)
	}
	return nil
}
