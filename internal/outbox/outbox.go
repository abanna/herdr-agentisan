// Package outbox prototypes transactional notification intents for SQLite.
// The caller owns the business transaction. Publication never runs inside it.
package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
)

// Schema is applied explicitly by the prototype's test application.
const Schema = `
-- Prototype only. Apply alongside the test application's business tables.
CREATE TABLE outbox (
    id TEXT PRIMARY KEY,
    subject TEXT NOT NULL,
    data BLOB NOT NULL,
    parent TEXT NOT NULL,
    created INTEGER NOT NULL,
    due INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    published INTEGER,
    first_mark INTEGER,
    stream_created INTEGER,
    sequence TEXT,
    duplicate INTEGER,
    parked INTEGER,
    CHECK (published IS NULL OR (first_mark IS NOT NULL AND stream_created IS NOT NULL AND sequence IS NOT NULL AND duplicate IS NOT NULL)),
    CHECK (published IS NULL OR parked IS NULL)
) STRICT;
CREATE INDEX due_outbox ON outbox(due, id) WHERE published IS NULL AND parked IS NULL;
CREATE TABLE failures (
    event TEXT NOT NULL,
    sequence TEXT NOT NULL,
    failed INTEGER NOT NULL,
    PRIMARY KEY(event, sequence)
) STRICT;

-- Keep the loss boundary visible even across a second loss of broker state.
CREATE TABLE replay_history (singleton INTEGER PRIMARY KEY CHECK(singleton=1), expired INTEGER NOT NULL) STRICT;
INSERT INTO replay_history VALUES(1,0);
`

// ErrOutbox identifies a rejected operation or storage failure.
var ErrOutbox = errors.New("notification outbox")

const insert = "INSERT INTO outbox(id,subject,data,parent,created,due) VALUES(?,?,?,?,?,?)"

func add(ctx context.Context, tx *sql.Tx, q string, e bus.Event, at time.Time) (int64, error) {
	if !e.Valid() || e.Data == nil {
		return 0, fmt.Errorf("%w: invalid event", ErrOutbox)
	}
	r, err := tx.ExecContext(ctx, q, e.ID, e.Subject, e.Data, e.Traceparent, at.UnixNano(), at.UnixNano())
	if err != nil {
		return 0, fmt.Errorf("%w: insert: %w", ErrOutbox, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%w: count: %w", ErrOutbox, err)
	}
	return n, nil
}

// Enqueue adds a new intent to the transaction that writes its source.
// Roll the transaction back on any error, including a duplicate ID.
func Enqueue(ctx context.Context, tx *sql.Tx, e bus.Event, at time.Time) error {
	_, err := add(ctx, tx, insert, e, at)
	return err
}

// Repair inserts gaps in a page of pending source records read by the caller
// under tx. The caller must reconstruct the same stable IDs as Enqueue.
func Repair(ctx context.Context, tx *sql.Tx, page []bus.Event, at time.Time) (int, error) {
	inserted := 0
	for _, e := range page {
		n, err := add(ctx, tx, insert+" ON CONFLICT(id) DO NOTHING", e, at)
		if err != nil {
			return 0, err
		}
		inserted += int(n)
	}
	return inserted, nil
}

// Fail stores a body-free terminal failure. Repeating after a lost
// settlement preserves the first timestamp.
func Fail(ctx context.Context, tx *sql.Tx, id string, sequence uint64, at time.Time) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO failures VALUES(?,?,?) ON CONFLICT(event,sequence) DO NOTHING", id, strconv.FormatUint(sequence, 10), at.UnixNano())
	if err != nil {
		return fmt.Errorf("%w: record failure: %w", ErrOutbox, err)
	}
	return nil
}

// Restart explicitly releases a parked event with a fresh retry budget.
func Restart(ctx context.Context, tx *sql.Tx, id string, at time.Time) error {
	return change(ctx, tx, "UPDATE outbox SET parked=NULL,attempts=0,due=? WHERE id=? AND parked IS NOT NULL", at.UnixNano(), id)
}

func change(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, q string, args ...any,
) error {
	r, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("%w: update: %w", ErrOutbox, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return fmt.Errorf("%w: updated count: %w", ErrOutbox, err)
	}
	if n != 1 {
		return fmt.Errorf("%w: no matching intent", ErrOutbox)
	}
	return nil
}

// Report identifies the attempted event even on publication failure.
// Empty ID and nil error mean the scan found no work.
type Report struct {
	ID      string
	Attempt int
	Parked  bool
}

// Relay processes at most one due row. Use one runner. A lost reply or
// interrupted mark leaves the same ID available for a later attempt.
func Relay(ctx context.Context, db *sql.DB, p bus.Publisher, now time.Time) (Report, error) {
	var e bus.Event
	var attempts int
	err := db.QueryRowContext(ctx, "SELECT id,subject,data,parent,attempts FROM outbox WHERE published IS NULL AND parked IS NULL AND due<=? ORDER BY due,id LIMIT 1", now.UnixNano()).Scan(&e.ID, &e.Subject, &e.Data, &e.Traceparent, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return Report{}, nil
	}
	if err != nil {
		return Report{}, fmt.Errorf("%w: scan: %w", ErrOutbox, err)
	}
	r := Report{ID: e.ID, Attempt: attempts + 1}
	ack, pubErr := p.Publish(ctx, e)
	if pubErr == nil && (ack.Sequence == 0 || ack.Created.IsZero()) {
		pubErr = fmt.Errorf("%w: missing publication receipt", ErrOutbox)
	}
	if pubErr != nil {
		pubErr = fmt.Errorf("%w: publish: %w", ErrOutbox, pubErr)
		ack = bus.Ack{}
	}
	err = record(ctx, db, r, ack, now)
	r.Parked = err == nil && pubErr != nil && r.Attempt == 5
	return r, errors.Join(pubErr, err)
}

func record(ctx context.Context, db *sql.DB, r Report, ack bus.Ack, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: begin mark: %w", ErrOutbox, err)
	}
	defer tx.Rollback() //nolint:errcheck // clean up an uncommitted update.
	if err = mark(ctx, tx, r, ack, now); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit mark: %w", ErrOutbox, err)
	}
	return nil
}

func mark(ctx context.Context, tx *sql.Tx, r Report, ack bus.Ack, now time.Time) error {
	var sent, parked sql.NullInt64
	due := now
	switch {
	case ack.Sequence != 0:
		sent = sql.NullInt64{Int64: now.UnixNano(), Valid: true}
	case r.Attempt == 5:
		parked = sql.NullInt64{Int64: now.UnixNano(), Valid: true}
	default:
		due = now.Add(time.Second << (r.Attempt - 1))
	}
	return change(ctx, tx, `UPDATE outbox SET attempts=?,due=?,published=?,parked=?,
 first_mark=coalesce(first_mark,?),stream_created=?,sequence=?,duplicate=? WHERE id=? AND attempts=? AND published IS NULL AND parked IS NULL`,
		r.Attempt, due.UnixNano(), sent, parked, sent, ack.Created.UnixNano(), strconv.FormatUint(ack.Sequence, 10), ack.Duplicate, r.ID, r.Attempt-1)
}

// Backlog summarizes unresolved events without any payload.
type Backlog struct {
	Due, Parked             int
	OldestDue, OldestParked time.Duration
}

// Inspect reports ages since the original intent, including retry delays.
func Inspect(ctx context.Context, db *sql.DB, now time.Time) (Backlog, error) {
	var b Backlog
	var due, park sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE parked IS NULL),count(parked),
 min(created) FILTER (WHERE parked IS NULL),min(created) FILTER (WHERE parked IS NOT NULL)
 FROM outbox WHERE published IS NULL AND (due<=? OR parked IS NOT NULL)`, now.UnixNano()).Scan(&b.Due, &b.Parked, &due, &park)
	if err != nil {
		return b, fmt.Errorf("%w: backlog: %w", ErrOutbox, err)
	}
	if due.Valid {
		b.OldestDue = max(0, now.Sub(time.Unix(0, due.Int64)))
	}
	if park.Valid {
		b.OldestParked = max(0, now.Sub(time.Unix(0, park.Int64)))
	}
	return b, nil
}
