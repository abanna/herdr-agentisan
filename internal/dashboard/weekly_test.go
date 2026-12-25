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

	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

func weeklyFrame(t *testing.T, used int) *snapshot.Snapshot {
	t.Helper()
	s := withUsage(t, allUsage)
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
		assert.Contains(t, got, "5h 23% →12:00")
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
	s = withUsage(t, "")
	require.NoError(t, json.Unmarshal([]byte(`{"weekly":{}}`), s))
	assert.Contains(t, render(80), "Claude  –")
	assert.Contains(t, render(80), "Codex   –")
}

func TestWeeklyColours(t *testing.T) {
	t.Parallel()
	for _, used := range []int{79, 80, 94, 95} {
		got := dashboard.Render(dashboard.Frame{Snapshot: weeklyFrame(t, used), Now: at}, 120, 24, lightColour())
		old := withUsage(t, `{"seven_day":{"used":`+strconv.Itoa(used)+`,"resets_at":"2026-10-16T09:00:00Z"}}`)
		want := dashboard.Render(dashboard.Frame{Snapshot: old, Now: at}, 120, 24, lightColour())
		assert.Equal(t, openingSGR(t, want, strconv.Itoa(used)+"%"), openingSGR(t, got, strconv.Itoa(100-used)+"%"))
	}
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
			assert.Equal(t, boss && h >= 11 && h < 13, strings.Contains(view(m), "7d 41%"), h)
			x, y := locate(t, view(m), "pee01")
			m, cmd := update(t, m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			run(t, m, cmd)
			require.Equal(t, []string{"pee01"}, rec.names())
		}
	}
}
