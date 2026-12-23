package daemon_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// TestBoardReadAnswersTheseBytes pins board.read's whole answer (A60), for
// the boss's latest posts and for each reader's unread ones.
func TestBoardReadAnswersTheseBytes(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	one := boardPost(t, st, "ha", "one")
	two := boardPost(t, st, "ha", "two")
	view := func(p store.BoardPost) string {
		return fmt.Sprintf(`{"seq":%d,"id":%q,"channel":"team","author_kind":"worker","author":"ha-coder-1","kind":"post","body":%q,"at":"2026-10-23T06:00:00Z"}`, p.Seq, p.ID, p.Body)
	}
	read := func(who daemon.BoardCaller, req daemon.BoardReadRequest) string {
		socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(who))
		data, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardRead, req)
		require.NoError(t, err)
		return string(data)
	}

	assert.Equal(t, fmt.Sprintf(`{"project":"ha","reader":"boss","posts":[%s,%s],"more":0,"mark":0,"newest":%d}`, view(two), view(one), two.Seq),
		read(theBoss, daemon.BoardReadRequest{All: true}), "the latest posts, as the panel reads them")
	assert.Equal(t,
		fmt.Sprintf(`{"project":"ha","reader":"user","posts":[%s,%s],"more":0,"mark":%d,"newest":%d}`, view(one), view(two), two.Seq, two.Seq),
		read(theUser, daemon.BoardReadRequest{}), "the user's unread posts")

	assert.Equal(t,
		fmt.Sprintf(`{"project":"ha","reader":"boss","posts":[%s,%s],"more":0,"mark":%d,"newest":%d}`, view(one), view(two), two.Seq, two.Seq),
		read(theBoss, daemon.BoardReadRequest{}), "the boss's unread posts")
}
