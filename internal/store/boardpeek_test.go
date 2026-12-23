package store_test

import (
	"database/sql"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

// newestPosts is project's newest posts, newest first, as the panel reads them.
func newestPosts(t *testing.T, s *store.Store, project string, limit int) ([]store.BoardPost, error) {
	t.Helper()
	page, err := s.PeekBoard(t.Context(), project, store.ReaderUser, nil, true, limit)
	return page.Posts, err
}

// TestPeekBoardFromEachCursor (A60, #232): the one read that moves no mark
// starts after a seq (below the reader's mark too), after the reader's own
// mark, or at the newest post, newest first, and answers where the reader
// stands. It moves neither mark.
func TestPeekBoardFromEachCursor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := open(t, dbPath(t))
	var seqs []int64
	for _, b := range []string{"one", "two", "three", "four", "five"} {
		seqs = append(seqs, post(t, s, teamPost("ha", "w", b)).Seq)
	}
	post(t, s, teamPost("web", "w", "not ours"))
	_, err := s.MarkSeen(ctx, "ha", store.ReaderBoss, seqs[2])
	require.NoError(t, err)
	boss := store.BoardState{Newest: seqs[4], Mark: seqs[2], Unread: 2}

	page, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, nil, false, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"four"}, bodies(page.Posts), "after the reader's own mark")
	require.NotNil(t, page.After)
	assert.Equal(t, seqs[2], *page.After)
	assert.Equal(t, 1, page.More)
	assert.Equal(t, boss, page.BoardState)

	page, err = s.PeekBoard(ctx, "ha", store.ReaderBoss, &seqs[0], false, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"two", "three"}, bodies(page.Posts), "after a seq below the mark")
	assert.Equal(t, seqs[0], *page.After)
	assert.Equal(t, 2, page.More)
	assert.Equal(t, boss, page.BoardState)

	page, err = s.PeekBoard(ctx, "ha", store.ReaderBoss, nil, true, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"five", "four"}, bodies(page.Posts), "the newest, newest first")
	assert.Nil(t, page.After)
	assert.Zero(t, page.More)
	assert.Equal(t, boss, page.BoardState)

	page, err = s.PeekBoard(ctx, "ha", store.ReaderUser, nil, false, store.MaxBoardRead)
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "three", "four", "five"}, bodies(page.Posts), "the user's own mark")
	assert.Equal(t, store.BoardState{Newest: seqs[4], Unread: 5}, page.BoardState)
	assert.Zero(t, page.More)

	page, err = s.PeekBoard(ctx, "ha", store.ReaderBoss, &seqs[4], false, 1)
	require.NoError(t, err)
	assert.Empty(t, page.Posts, "caught up")
	assert.Zero(t, page.More)

	negative := int64(-1)
	for name, bad := range map[string]func() error{
		"after and newest": func() error {
			_, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, &seqs[0], true, 1)
			return err
		},
		"a negative seq": func() error {
			_, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, &negative, false, 1)
			return err
		},
		"no reader": func() error { _, err := s.PeekBoard(ctx, "ha", "worker", nil, false, 1); return err },
		"no limit":  func() error { _, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, nil, false, 0); return err },
	} {
		require.ErrorIs(t, bad(), store.ErrInvalid, name)
	}
	for reader, mark := range map[string]int64{store.ReaderBoss: seqs[2], store.ReaderUser: 0} {
		st, err := s.BoardStatus(ctx, "ha", reader)
		require.NoError(t, err)
		assert.Equal(t, mark, st.Mark, "a peek moves no mark")
	}
}

// TestPeekBoardPageAndMarkAreOneSnapshot (#232): the page and where the
// reader stands are read in one transaction, so a read or a post between
// them never makes the answer disagree with itself.
func TestPeekBoardPageAndMarkAreOneSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := open(t, dbPath(t))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			p, _ := s.Post(ctx, teamPost("ha", "w", "busy"))
			_, _ = s.MarkSeen(ctx, "ha", store.ReaderBoss, p.Seq)
		}
	})
	for range 200 {
		page, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, nil, false, 3)
		require.NoError(t, err)
		require.NotNil(t, page.After)
		assert.Equal(t, page.Mark, *page.After, "after the mark the same answer reports")
		assert.Equal(t, page.Unread, len(page.Posts)+page.More, "the page and the count agree")
		for _, p := range page.Posts {
			assert.Greater(t, p.Seq, page.Mark)
			assert.LessOrEqual(t, p.Seq, page.Newest)
		}
	}
	close(stop)
	wg.Wait()
}

// TestPeekBoardWaitsOnNoWriter (#310): a peek is a read, so it answers while
// another connection holds the write lock, and so never takes that lock from
// a daemon about to post.
func TestPeekBoardWaitsOnNoWriter(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	s := open(t, path)
	post(t, s, teamPost("ha", "w", "one"))
	writer, err := sql.Open("sqlite", path+"?_txlock=immediate")
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Close() })
	held, err := writer.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer held.Rollback() //nolint:errcheck // releases the lock; nothing to keep

	posts, err := newestPosts(t, s, "ha", 1)
	require.NoError(t, err, "a peek needs no write lock")
	assert.Equal(t, []string{"one"}, bodies(posts))
}
