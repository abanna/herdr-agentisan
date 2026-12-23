package store_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

const chosenID = "00000000000000000000000001"

func TestMessageStatusShowsClaimReturnAndBoardOutcome(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := t.Context()
	seedWorker(t, s, "w", "p", 1)
	status := func(id, state string, attempts int) store.MessageStatus {
		t.Helper()
		got, err := s.MessageStatus(ctx, id, pane, store.Origin{})
		require.NoError(t, err)
		assert.Equal(t, state, got.State)
		assert.Equal(t, attempts, got.Attempts)
		return got
	}
	m, err := s.SendFrom(ctx, worker("w"), pane, "stop", t1, chosenID, store.Origin{Project: "sending"})
	require.NoError(t, err)
	assert.Equal(t, chosenID, m.ID)
	assert.Equal(t, t1, m.CreatedAt)
	status(m.ID, "queued", 0)
	claim(t, s, worker("w"))
	status(m.ID, "dispatching", 1)
	require.NoError(t, s.Requeue(ctx, m.ID, "busy", t1))
	status(m.ID, "queued", 1)
	claim(t, s, worker("w"))
	require.NoError(t, s.Delivered(ctx, m.ID, t1))
	assert.Equal(t, "busy", status(m.ID, "delivered", 2).Reason)

	returned := send(t, s, worker("w"), pane, "back")
	retire(t, s, "w")
	_, err = s.ReturnToBoss(ctx, "w", "agentisan", boss, t1)
	require.NoError(t, err)
	got := status(returned.ID, "queued", 0)
	assert.Equal(t, boss, got.To)
	assert.Equal(t, "w", got.ReturnedFrom)
	long := store.Address{Kind: store.KindPane, ID: strings.Repeat("p", 300)}
	refused := insertMessage(t, s, store.Message{To: boss, From: long, Body: "refused"})
	postQueued(t, s)
	status(returned.ID, "delivered", 0)
	failed, err := s.MessageStatus(ctx, refused.ID, long, store.Origin{})
	require.NoError(t, err)
	assert.Equal(t, store.MessageFailed, failed.State)
	assert.Zero(t, failed.Attempts)
	assert.Contains(t, failed.Reason, "board refused")
	crash := send(t, s, boss, pane, "crash")
	claim(t, s, boss)
	_, err = s.RecoverDispatching(ctx, "unknown", t1)
	require.NoError(t, err)
	assert.Equal(t, "unknown", status(crash.ID, "failed", 1).Reason)
}

func TestMessageStatusOmitsBodyAndHidesMissingRows(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := t.Context()
	origin := store.Origin{Project: "sending"}
	m, err := s.SendFrom(ctx, boss, pane, "private", t1, chosenID, origin)
	require.NoError(t, err)
	got, err := s.MessageStatus(ctx, m.ID, boss, origin)
	require.NoError(t, err)
	data, err := json.Marshal(got)
	require.NoError(t, err)
	for _, hidden := range []string{"private", "body", "sending", "generation"} {
		assert.NotContains(t, string(data), hidden)
	}
	_, err = s.MessageStatus(ctx, m.ID, boss, store.Origin{Project: "recipient"})
	require.ErrorIs(t, err, store.ErrNoMessage)
	_, err = s.MessageStatus(ctx, strings.Repeat("0", 26), boss, origin)
	require.ErrorIs(t, err, store.ErrNoMessage)
	claim(t, s, boss)
	require.NoError(t, s.Delivered(ctx, m.ID, t1))
	_, err = s.PruneMessages(ctx, t1.Add(15*24*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, queryRows(t, store.DB(s), "SELECT * FROM send_origins"))
	_, err = s.MessageStatus(ctx, m.ID, pane, origin)
	require.ErrorIs(t, err, store.ErrNoMessage)
}

func TestSendOriginAndBindingAreAtomic(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := t.Context()
	seedWorker(t, s, "w", "p", 1)
	from := store.Origin{Project: "agentisan", Terminal: terminal("p"), Generation: 1}
	queue := func(o store.Origin) error {
		_, err := s.SendFrom(ctx, boss, worker("w"), "stop", t1, chosenID, o)
		return err
	}
	stale := from
	stale.Terminal = "different"
	require.ErrorIs(t, queue(stale), store.ErrNotBound)
	_, err := store.DB(s).ExecContext(ctx, "CREATE TRIGGER reject_origin BEFORE INSERT ON send_origins BEGIN SELECT RAISE(ABORT, 'no'); END")
	require.NoError(t, err)
	require.ErrorIs(t, queue(from), store.ErrStore)
	assert.Empty(t, queryRows(t, store.DB(s), "SELECT id FROM messages"))
	_, err = store.DB(s).ExecContext(ctx, "DROP TRIGGER reject_origin")
	require.NoError(t, err)
	require.NoError(t, queue(from))
	retire(t, s, "w")
	reuse(t, s, "w")
	require.ErrorIs(t, queue(from), store.ErrNotBound)
	from.Generation++
	_, err = s.MessageStatus(ctx, chosenID, worker("w"), from)
	require.ErrorIs(t, err, store.ErrNoMessage)
	_, err = s.MessageStatus(ctx, chosenID, boss, from)
	require.NoError(t, err)
}
