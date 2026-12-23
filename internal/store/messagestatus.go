package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrIDConflict refuses even an identical second send.
var ErrIDConflict = errors.New("message ID already in use")

// Origin identifies the sending team and pins a worker to its live binding.
type Origin struct {
	Project    string
	Terminal   string
	Generation int64
}

// MessageStatus is the current route and outcome. ReturnedFrom names the
// original worker when the route changed.
type MessageStatus struct {
	ID           string  `json:"id"`
	From         Address `json:"from"`
	To           Address `json:"to"`
	ReturnedFrom string  `json:"returned_from"`
	State        string  `json:"state"`
	Attempts     int     `json:"attempts"`
	Reason       string  `json:"reason"`
}

// MessageStatus reveals neither body nor existence outside the sender and
// the current boss of the original sending project.
func (s *Store) MessageStatus(ctx context.Context, id string, who Address, o Origin) (MessageStatus, error) {
	var m MessageStatus
	err := s.db.QueryRowContext(ctx, `SELECT id, sender_kind, sender, recipient_kind, recipient, returned_from, state, attempts, reason
FROM messages LEFT JOIN send_origins ON message_id = id
WHERE id = ?1 AND (
    (?2 = 'boss' AND send_origins.project = ?4) OR
    (sender_kind = ?2 AND sender = ?3 AND (?2 = 'pane' OR
        (?2 = 'worker' AND sender_generation = ?5 AND EXISTS (
            SELECT 1 FROM workers WHERE logical_id = ?3 AND generation = ?5 AND terminal_id = ?6 AND retired_at IS NULL)))))`,
		id, who.Kind, who.ID, o.Project, o.Generation, o.Terminal).Scan(&m.ID, &m.From.Kind, &m.From.ID, &m.To.Kind, &m.To.ID, &m.ReturnedFrom, &m.State, &m.Attempts, &m.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return MessageStatus{}, ErrNoMessage
	}
	if err != nil {
		return MessageStatus{}, fmt.Errorf("%w: message status: %w", ErrStore, err)
	}
	return m, nil
}
