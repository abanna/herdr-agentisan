package dashboard_test

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/stretchr/testify/require"
)

func numbered(from, to int64) daemon.BoardReadResult {
	r := daemon.BoardReadResult{Newest: to}
	for seq := to; seq >= from; seq-- {
		r.Posts = append(r.Posts, daemon.BoardPostView{Seq: seq, Channel: "team", Body: fmt.Sprintf("POST-%02d", seq)})
	}
	return r
}

// polled runs the panel's commands, reads, marks and 3 s ticks, n times; the
// clock is synctest's.
func polled(t *testing.T, m dashboard.Model, cmd tea.Cmd, n int) (dashboard.Model, tea.Cmd) {
	t.Helper()
	for range n {
		m, cmd = update(t, m, cmd())
	}
	return m, cmd
}

func boardOn(t *testing.T, b *boardSource, h int) (dashboard.Model, tea.Cmd) {
	t.Helper()
	m := dashboard.New(t.Context(), dashboard.Config{Board: b, Options: plain})
	m, _ = update(t, m, tea.WindowSizeMsg{Width: 80, Height: h})
	return boardKey(t, m, "b")
}

// TestBoardMarksNothingWhileNoPostIsDrawn: a terminal too short for a post's
// row marks none, and a taller one draws the post and marks it.
func TestBoardMarksNothingWhileNoPostIsDrawn(t *testing.T) {
	t.Parallel()
	for h := 1; h <= 12; h++ {
		t.Run(fmt.Sprintf("%d rows", h), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := &boardSource{result: numbered(1, 2)}
				m, cmd := boardOn(t, b, h)
				m, cmd = polled(t, m, cmd, 2)
				drawn := h >= 7 && h != 9 // the boxed header starts at 9
				require.Equal(t, drawn, strings.Contains(m.View().Content, "POST-02"))
				require.Equal(t, drawn, b.marks == 1)
				m, _ = update(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
				polled(t, m, cmd, 3)
				require.EqualValues(t, 2, b.upto, "a taller terminal draws and marks it")
			})
		})
	}
}

// TestBoardMarksThroughTheNewestPostDrawn: a post that arrives above the rows
// on screen, or under the help, stays unread until it is drawn.
func TestBoardMarksThroughTheNewestPostDrawn(t *testing.T) {
	t.Parallel()
	help := tea.KeyPressMsg{Code: '?', Text: "?"}
	for name, tc := range map[string]struct {
		away, back []tea.KeyPressMsg
		newest     int64 // of the posts after the arrivals; 30 were read
		upto       int64 // the mark while the newest is not drawn
	}{
		"untouched":     {back: repeat(keyUp, 3), newest: 33, upto: 32},
		"scrolled down": {away: repeat(keyDown, 5), back: repeat(keyUp, 6), newest: 31},
		"help":          {away: repeat(help, 1), back: repeat(help, 1), newest: 31},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := &boardSource{result: numbered(1, 30)}
				b.result.Mark = 30
				m, cmd := boardOn(t, b, 12) // room for three posts
				m, cmd = polled(t, m, cmd, 1)
				m, _ = press(t, m, tc.away...)
				b.result = numbered(1, tc.newest)
				b.result.Mark = 30
				m, cmd = polled(t, m, cmd, 3)
				newest := fmt.Sprintf("POST-%02d", tc.newest)
				require.NotContains(t, m.View().Content, newest)
				require.Equal(t, tc.upto, b.upto)
				m, _ = press(t, m, tc.back...)
				require.Contains(t, m.View().Content, newest)
				polled(t, m, cmd, 3)
				require.Equal(t, tc.newest, b.upto)
			})
		})
	}
}

// TestBoardMarksOnlyWhatAnExpandedPostLeavesOnScreen: an expanded post's extra
// line pushes the newest post off the screen, and it stays unread until the
// post is collapsed.
func TestBoardMarksOnlyWhatAnExpandedPostLeavesOnScreen(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		arrived := func(to int64) daemon.BoardReadResult {
			r := numbered(1, to)
			r.Mark = 30
			r.Posts[to-30].Body = "POST-30\nits second line"
			return r
		}
		b := &boardSource{result: arrived(30)}
		m, cmd := boardOn(t, b, 12) // room for three rows
		m, cmd = polled(t, m, cmd, 1)
		m, _ = boardKey(t, m, "enter")
		b.result = arrived(32)
		m, cmd = polled(t, m, cmd, 3)
		require.Contains(t, m.View().Content, "its second line")
		require.Contains(t, m.View().Content, "POST-31")
		require.NotContains(t, m.View().Content, "POST-32")
		require.EqualValues(t, 31, b.upto)
		m, _ = boardKey(t, m, "enter")
		require.Contains(t, m.View().Content, "POST-32")
		polled(t, m, cmd, 3)
		require.EqualValues(t, 32, b.upto)
	})
}

// TestBoardWithNoPostsMarksNothing: an empty board has no post to mark.
func TestBoardWithNoPostsMarksNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := &boardSource{}
		m, cmd := boardOn(t, b, 24)
		m, _ = polled(t, m, cmd, 3)
		require.Contains(t, m.View().Content, "no posts yet")
		require.Zero(t, b.marks)
	})
}
