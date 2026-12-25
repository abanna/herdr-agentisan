package dashboard_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

func weeklyFrame(t *testing.T, used int) *snapshot.Snapshot {
	t.Helper()
	s := fixture(t, "full")
	require.NoError(t, json.Unmarshal([]byte(`{"weekly":{
 "claude":{"used":`+strconv.Itoa(used)+`,"reported_at":"2026-10-09T17:16:01Z","resets_at":"2026-10-10T02:00:00Z"},
 "codex":{"used":59,"reported_at":"2026-10-09T15:19:00Z","resets_at":"2026-10-10T02:00:00Z"}}}`), s))
	return s
}

func TestWeeklyHeader(t *testing.T) {
	t.Parallel()
	s := weeklyFrame(t, 12)
	now := at.In(time.FixedZone("UTC-6", -6*3600))
	render := func(w int) string { return dashboard.Render(dashboard.Frame{Snapshot: s, Now: now}, w, 24, plain) }
	for _, w := range []int{80, 120} {
		got := render(w)
		assert.NotContains(t, got, "5h ")
		assert.NotContains(t, got, "7d ")
		assert.Contains(t, got, "Claude  88% left this week · resets Oct 9, 8:00 pm")
		assert.Contains(t, got, "Codex   41% left this week · resets Oct 9, 8:00 pm · reported 2h ago")
		assert.Equal(t, 1, strings.Count(got, "reported "))
	}
	now = now.Add(time.Second)
	assert.Contains(t, render(55), "Claude  88% left this week · reported 3m ago")
	s.Boss = nil
	assert.Contains(t, render(80), "Codex   41% left this week")
	now = time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC)
	assert.Contains(t, render(80), "Claude  –")
	assert.Contains(t, render(80), "Codex   –")
	now = now.Add(time.Second)
	assert.NotContains(t, render(80), "left this week")
	s = fixture(t, "full")
	require.NoError(t, json.Unmarshal([]byte(`{"weekly":{}}`), s))
	assert.Contains(t, render(80), "Claude  –")
	assert.Contains(t, render(80), "Codex   –")
}

func TestWeeklyColours(t *testing.T) {
	t.Parallel()
	colour := func(used int) string {
		got := dashboard.Render(dashboard.Frame{Snapshot: weeklyFrame(t, used), Now: at}, 120, 24, lightColour())
		return openingSGR(t, got, strconv.Itoa(100-used)+"%")
	}
	assert.Equal(t, colour(0), colour(79))
	assert.Equal(t, colour(80), colour(94))
	assert.Equal(t, colour(95), colour(100))
	assert.NotEqual(t, colour(79), colour(80))
	assert.NotEqual(t, colour(94), colour(95))
}

func TestWeeklyLayoutAndHits(t *testing.T) {
	t.Parallel()
	for h := 10; h <= 14; h++ {
		for _, boss := range []bool{true, false} {
			s := weeklyFrame(t, 0)
			if !boss {
				s.Boss = nil
			}
			rec := &recorder{}
			m := started(t, config(&script{steps: []func() (snapshot.Snapshot, error){serve(s)}}, rec), 80, h)
			assert.Equal(t, h >= 13, strings.Contains(view(m), "Claude  100%"), h)
			assert.NotContains(t, view(m), "effort", h)
			assert.Equal(t, !boss, strings.Contains(view(m), "boss ▸ not running"), h)
			header := strings.Split(view(m), "\n")
			if h >= 13 {
				assert.Contains(t, header[3], "Claude  100%")
				assert.Contains(t, header[4], "Codex   41%")
				assert.True(t, strings.HasPrefix(header[5], "╰"))
			} else {
				assert.True(t, strings.HasPrefix(header[3], "╰"))
			}
			x, y := locate(t, view(m), "pee01")
			m, cmd := update(t, m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			run(t, m, cmd)
			require.Equal(t, []string{"pee01"}, rec.names())
		}
	}
}

func TestHeaderWithoutWeeklyRows(t *testing.T) {
	t.Parallel()
	f := dashboard.Frame{Snapshot: fixture(t, "full"), Now: at}
	for _, h := range []int{10, 11, 12, 13, 14, 24} {
		rows := lines(dashboard.Render(f, 80, h, plain))
		assert.True(t, strings.HasPrefix(rows[3], "╰"), h)
		assert.Contains(t, rows[5], "CODERS", h)
	}
}

// The board must show any post it marks seen, including at the weekly cutoff.
func TestWeeklyRowsLeaveRoomForAPost(t *testing.T) {
	t.Parallel()
	for _, h := range []int{10, 11, 12, 13, 14} {
		for _, w := range []int{40, 80} {
			t.Run(strconv.Itoa(w)+"x"+strconv.Itoa(h), func(t *testing.T) {
				t.Parallel()
				open := func(board *boardSource) dashboard.Model {
					cfg := config(&script{steps: []func() (snapshot.Snapshot, error){serve(weeklyFrame(t, 12))}}, &recorder{})
					cfg.Board = board
					return started(t, cfg, w, h)
				}
				// body is what m draws under the header's box.
				body := func(m dashboard.Model) string {
					_, under, ok := strings.Cut(view(m), "\n╰")
					require.True(t, ok, "the header is a box")
					return under
				}

				src := &boardSource{result: daemon.BoardReadResult{Newest: 1, Posts: []daemon.BoardPostView{{Seq: 1, At: at, Channel: "team", Author: "qa", Kind: "note", Body: "XYZ"}}}}
				m, read := boardKey(t, open(src), "b")
				m, mark := update(t, m, read())
				require.NotNil(t, mark)
				mark()
				require.Equal(t, 1, src.marks, "the open board marks the post seen")
				assert.Contains(t, body(m), "XYZ", "so the post is drawn")

				m, read = boardKey(t, open(&boardSource{err: daemon.ErrNotAllowed}), "b")
				m, _ = update(t, m, read())
				assert.Contains(t, body(m), "the board reads", "the refusal")

				m = open(&boardSource{})
				assert.Equal(t, h >= 13, strings.Contains(view(m), "Claude  88%"))
				assert.Contains(t, body(m), "▸", "the selected agent")
				group, _ := update(t, m, digit('1'))
				assert.Contains(t, body(group), "▸", "the group view's selected box")
				git, _ := update(t, m, keyG)
				assert.Contains(t, body(git), "▸", "the git view's selected row")
			})
		}
	}
}
