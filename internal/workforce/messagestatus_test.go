package workforce_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestMessageStatusUsesSendingTeamAcrossProjects(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	ctx := t.Context()
	coder := f.worker(t, "ha-coder-1", "coder")
	other := f.h.addTab(f.h.addWorkspace("assay"), "as-boss", "claude", "working")
	scratch := f.h.addTab(f.ws, "scratch", "", "")
	for _, sender := range []string{coder.PaneID, f.boss, scratch} {
		m, err := f.svc.Send(ctx, workforce.SendRequest{To: "as-boss", Body: "private", CallerPane: sender})
		require.NoError(t, err)
		read := func(pane string) error {
			who := func([]herdr.PaneInfo) (string, error) { return pane, nil }
			got, err := f.svc.MessageStatus(ctx, m.ID, who)
			if err == nil {
				assert.Equal(t, m.ID, got.ID)
				assert.Equal(t, store.Address(m.From), got.From)
			}
			return err
		}
		require.NoError(t, read(sender))
		require.NoError(t, read(f.boss))
		require.ErrorIs(t, read(other), store.ErrNoMessage)
		if sender == coder.PaneID {
			f.exec(t, "UPDATE workers SET generation = generation + 1 WHERE logical_id = 'ha-coder-1'")
			require.ErrorIs(t, read(sender), store.ErrNoMessage)
		}
	}
}

func TestPreassignedSendCannotUseWorkerFallback(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	f.worker(t, "ha-coder-1", "coder")
	req := workforce.SendRequest{
		To: "boss", Body: "x", Worker: "ha-coder-1", CallerPane: f.boss,
		MessageID: "01J00000000000000000000001",
	}
	_, err := f.svc.Send(t.Context(), req)
	require.ErrorIs(t, err, workforce.ErrUnknownSender)
}
