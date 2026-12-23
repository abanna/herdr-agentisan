package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// peekBoard serves the board ops on a store holding ha's posts one to five
// and another team's, placing each caller as who says.
func peekBoard(t *testing.T) (*store.Store, string, *atomic.Pointer[daemon.BoardCaller], []int64) {
	t.Helper()
	st := boardStore(t)
	var seqs []int64
	for _, b := range []string{"one", "two", "three", "four", "five"} {
		seqs = append(seqs, boardPost(t, st, "ha", b).Seq)
	}
	boardPost(t, st, "web", "not ha's")
	var who atomic.Pointer[daemon.BoardCaller]
	who.Store(&theBoss)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		if c := who.Load(); c != nil {
			return *c, nil
		}
		return daemon.BoardCaller{}, fmt.Errorf("%w: a worker", daemon.ErrNotAllowed)
	})
	return st, socket, &who, seqs
}

func viewBodies(ps []daemon.BoardPostView) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Body)
	}
	return out
}

// keysOf is the keys of a JSON object, sorted.
func keysOf(t *testing.T, data json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func marksOf(t *testing.T, st *store.Store) [2]int64 {
	t.Helper()
	var out [2]int64
	for i, reader := range []string{store.ReaderBoss, store.ReaderUser} {
		s, err := st.BoardStatus(t.Context(), "ha", reader)
		require.NoError(t, err)
		out[i] = s.Mark
	}
	return out
}

// TestBoardPeekAnswersWhereTheCallerStands (#232): a peek with no after
// starts at the caller's own mark, the boss's or the user's as the kernel
// places it, and answers that mark and the newest seq with the page. It
// moves neither mark; a worker is refused.
func TestBoardPeekAnswersWhereTheCallerStands(t *testing.T) {
	t.Parallel()
	st, socket, who, seqs := peekBoard(t)
	_, err := st.MarkSeen(t.Context(), "ha", store.ReaderBoss, seqs[2])
	require.NoError(t, err)
	_, err = st.MarkSeen(t.Context(), "ha", store.ReaderUser, seqs[0])
	require.NoError(t, err)

	data, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardPeek, json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"after", "mark", "more", "newest", "posts", "project", "reader"}, keysOf(t, data))
	var boss daemon.BoardReadResult
	require.NoError(t, json.Unmarshal(data, &boss))
	assert.Equal(t, []string{"four", "five"}, viewBodies(boss.Posts))
	assert.Equal(t, store.ReaderBoss, boss.Reader)
	assert.Equal(t, seqs[2], boss.Mark)
	assert.Equal(t, seqs[4], boss.Newest, "the newest of ha's posts")
	var after struct {
		After *int64 `json:"after"`
	}
	require.NoError(t, json.Unmarshal(data, &after))
	require.NotNil(t, after.After, "the answer says where the page started")
	assert.Equal(t, seqs[2], *after.After)

	who.Store(&theUser)
	user, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"two", "three"}, viewBodies(user.Posts))
	assert.Equal(t, seqs[0], user.Mark)
	assert.Equal(t, 2, user.More)

	who.Store(nil)
	_, err = boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, json.RawMessage(`{}`))
	assert.Equal(t, "not_allowed", refusedWith(t, err))
	assert.Equal(t, [2]int64{seqs[2], seqs[0]}, marksOf(t, st), "a peek moves no mark")
}

// TestALostReadCostsNoPost (A81, #271): board read's caller hangs up one byte
// into the answer, so the daemon's read has ended and its posts reach nobody.
// It has moved no mark: the next read returns every post, and board.seen then
// marks what that one printed.
func TestALostReadCostsNoPost(t *testing.T) {
	t.Parallel()
	st, socket, _, seqs := peekBoard(t)
	conn, err := net.Dial("unix", socket)
	require.NoError(t, err)
	_, err = conn.Write([]byte(`{"v":1,"op":"board.peek","args":{"limit":50}}` + "\n"))
	require.NoError(t, err)
	n, err := conn.Read(make([]byte, 1))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoError(t, conn.Close())
	assert.Equal(t, [2]int64{0, 0}, marksOf(t, st), "the lost read marked nothing")

	got, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "three", "four", "five"}, viewBodies(got.Posts))
	_, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: seqs[4], BossProject: &got.Project})
	require.NoError(t, err)
	assert.Equal(t, [2]int64{seqs[4], 0}, marksOf(t, st))
}

// TestBoardPeekBelowTheMark (#232, the customer's first condition): a peek
// may start below the caller's own mark, to read one known post again.
func TestBoardPeekBelowTheMark(t *testing.T) {
	t.Parallel()
	st, socket, _, seqs := peekBoard(t)
	_, err := st.MarkSeen(t.Context(), "ha", store.ReaderBoss, seqs[3])
	require.NoError(t, err)
	got, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{After: &seqs[0], Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"two"}, viewBodies(got.Posts))
	assert.Equal(t, [2]int64{seqs[3], 0}, marksOf(t, st))
}

// TestBoardReadAllIsTheNewestPeek (#232, #270): board.read with all is the
// one read that moves no mark, from its newest end: the newest posts, read
// or not, at or before the mark or not, newest first, 50 unless a limit
// says otherwise, more 0, with exactly the keys it has always answered.
func TestBoardReadAllIsTheNewestPeek(t *testing.T) {
	t.Parallel()
	st, socket, _, seqs := peekBoard(t)
	for range 55 {
		seqs = append(seqs, boardPost(t, st, "ha", "later").Seq)
	}
	_, err := st.MarkSeen(t.Context(), "ha", store.ReaderBoss, seqs[57])
	require.NoError(t, err)

	data, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardRead, daemon.BoardReadRequest{All: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"mark", "more", "newest", "posts", "project", "reader"}, keysOf(t, data))
	var got daemon.BoardReadResult
	require.NoError(t, json.Unmarshal(data, &got))
	require.Len(t, got.Posts, daemon.DefaultBoardLimit)
	assert.Equal(t, seqs[59], got.Posts[0].Seq, "newest first")
	assert.Equal(t, seqs[10], got.Posts[49].Seq)
	assert.Zero(t, got.More)
	assert.Equal(t, seqs[57], got.Mark)
	assert.Equal(t, seqs[59], got.Newest)

	all, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardRead, daemon.BoardReadRequest{All: true, Limit: store.MaxBoardRead})
	require.NoError(t, err)
	assert.Len(t, all.Posts, 60, "posts at or before the mark too")
	assert.Equal(t, [2]int64{seqs[57], 0}, marksOf(t, st), "moves no mark")
}

// TestOldBoardRequestsStillAnswer (#232, #270): a command line of an older
// build sends board.read {all} and board.peek {after, limit}; this daemon
// answers both as before, so a recovery step never meets a daemon of
// another build that refuses it.
func TestOldBoardRequestsStillAnswer(t *testing.T) {
	t.Parallel()
	st, socket, _, _ := peekBoard(t)
	for _, tc := range []struct {
		op, args string
		want     []string
	}{
		{daemon.OpBoardRead, `{"all":true}`, []string{"five", "four", "three", "two", "one"}},
		{daemon.OpBoardRead, `{"limit":2,"all":true}`, []string{"five", "four"}},
		{daemon.OpBoardPeek, `{"after":0,"limit":3}`, []string{"one", "two", "three"}},
		{daemon.OpBoardPeek, `{"after":0,"limit":200}`, []string{"one", "two", "three", "four", "five"}},
	} {
		got, err := boardOp[daemon.BoardReadResult](t, socket, tc.op, json.RawMessage(tc.args))
		require.NoError(t, err, tc.args)
		assert.Equal(t, tc.want, viewBodies(got.Posts), tc.args)
		assert.Equal(t, "ha", got.Project, tc.args)
	}
	assert.Equal(t, [2]int64{0, 0}, marksOf(t, st))
}
