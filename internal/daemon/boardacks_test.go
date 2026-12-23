package daemon_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// TestBoardReadWithoutAcksIsUnchanged (A74, PR 1c): the board's reads
// ask board_acks whether each post is acknowledged, and board.read's and
// board.peek's answers carry nothing of it. With no acknowledgement it answers the boss
// and the user byte for byte as before the table, and an acknowledgement
// recorded in the store changes no byte of it either: nothing the daemon
// serves reads it before PR 3c.
func TestBoardReadWithoutAcksIsUnchanged(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	one := boardPost(t, st, "ha", "one")
	two := boardPost(t, st, "ha", "two")
	view := func(p store.BoardPost) string {
		return fmt.Sprintf(`{"seq":%d,"id":%q,"channel":"team","author_kind":"worker","author":"ha-coder-1","kind":"post","body":%q,"at":"2026-10-23T06:00:00Z"}`, p.Seq, p.ID, p.Body)
	}
	read := func(who daemon.BoardCaller, op string, req any) string {
		socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(who))
		data, err := daemon.Workforce(t.Context(), socket, op, req)
		require.NoError(t, err)
		return string(data)
	}

	latest := fmt.Sprintf(`{"project":"ha","reader":"boss","posts":[%s,%s],"more":0,"mark":0,"newest":%d}`, view(two), view(one), two.Seq)
	assert.Equal(t, latest, read(theBoss, daemon.OpBoardRead, daemon.BoardReadRequest{All: true}), "the latest posts, as the panel reads them")
	assert.Equal(t,
		fmt.Sprintf(`{"project":"ha","reader":"user","posts":[%s,%s],"more":0,"mark":0,"newest":%d,"after":0}`, view(one), view(two), two.Seq),
		read(theUser, daemon.OpBoardPeek, daemon.BoardPeekRequest{}), "the user's unread posts")

	_, err := st.AckPost(t.Context(), "ha", one.Seq, boardNow)
	require.NoError(t, err)
	assert.Equal(t, latest, read(theBoss, daemon.OpBoardRead, daemon.BoardReadRequest{All: true}), "an acknowledgement changes no byte of the answer")
	assert.Equal(t,
		fmt.Sprintf(`{"project":"ha","reader":"boss","posts":[%s,%s],"more":0,"mark":0,"newest":%d,"after":0}`, view(one), view(two), two.Seq),
		read(theBoss, daemon.OpBoardPeek, daemon.BoardPeekRequest{}), "the boss's unread posts, one of them acknowledged")
}
