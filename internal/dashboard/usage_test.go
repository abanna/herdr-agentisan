package dashboard_test

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

const (
	noUsage  = "effort – · mode – · fast – · 5h – · 7d –"
	allUsage = `{"effort":"high","fast":false,"five_hour":{"used":23,"resets_at":"2026-10-09T18:00:00Z"},"seven_day":{"used":41,"resets_at":"2026-10-16T09:00:00Z"}}`
)

// withUsage is full's snapshot with its boss's usage as sent, "" for none.
func withUsage(t *testing.T, usage string) *snapshot.Snapshot {
	t.Helper()
	raw, err := os.ReadFile("testdata/full.json")
	require.NoError(t, err)
	doc := string(raw)
	if usage != "" {
		doc = strings.Replace(doc, `"boss": {`, `"boss": {"usage": `+usage+`, `, 1)
	}
	s, err := snapshot.Decode(strings.NewReader(doc))
	require.NoError(t, err)
	return &s
}

// usageFrame is s drawn w x h as plain text lines.
func usageFrame(s *snapshot.Snapshot, w, h int) []string {
	return lines(ansi.Strip(dashboard.Render(dashboard.Frame{Snapshot: s, Now: at, Btop: true}, w, h, plain)))
}

// TestUsageLineIsAlwaysDrawnWithABoss (#280): the header's third line is
// there while there is a boss, a dash for each value not reported, so the
// groups never shift; with no boss there is none.
func TestUsageLineIsAlwaysDrawnWithABoss(t *testing.T) {
	t.Parallel()
	for usage, want := range map[string]string{
		"":       noUsage,
		"{}":     noUsage,
		allUsage: "effort high · mode – · fast off · 5h 23% →18:00 · 7d 41% →Fri 09:00",
		`{"fast":true,"five_hour":{"used":7,"resets_at":"2026-10-09T17:19:01Z"}}`: "effort – · mode – · fast on · 5h 7% →17:19 · 7d –",
		// A window that resets now, or has, is no longer known.
		`{"effort":"max","five_hour":{"used":7,"resets_at":"2026-10-09T17:19:00Z"}}`: "effort max · mode – · fast – · 5h – · 7d –",
	} {
		for _, w := range []int{80, 120} {
			got := usageFrame(withUsage(t, usage), w, 24)
			assert.Equal(t, "│ "+want, strings.TrimRight(strings.TrimSuffix(got[3], "│"), " "), "width %d", w)
			assert.True(t, strings.HasPrefix(got[4], "╰"), "the box closes under it")
			assert.Contains(t, got[6], "CODERS", "the groups start on one row whatever is reported")
		}
	}
	s := withUsage(t, "")
	s.Boss = nil
	got := usageFrame(s, 80, 24)
	assert.True(t, strings.HasPrefix(got[3], "╰"), "no boss, no third line")
	assert.Contains(t, got[5], "CODERS")
}

// TestUsageLineAtHeights10And11 (#280): 10 rows have no room for the line and
// a board's post, so the box closes as before; 11 have.
func TestUsageLineAtHeights10And11(t *testing.T) {
	t.Parallel()
	s := withUsage(t, allUsage)
	ten, eleven := usageFrame(s, 80, 10), usageFrame(s, 80, 11)
	assert.NotContains(t, strings.Join(ten, "\n"), "effort")
	assert.True(t, strings.HasPrefix(ten[3], "╰"))
	assert.Contains(t, ten[5], "CODERS")
	assert.Contains(t, eleven[3], "effort high")
	assert.True(t, strings.HasPrefix(eleven[4], "╰"))
	assert.Contains(t, eleven[6], "CODERS")
}

// TestTheUsageLineLeavesRoomForAPost (#280): from the last height without
// the line to two with it, whatever a panel acts on is drawn: the post an
// open board marks seen, a refusal, and the selected agent, box and git row.
func TestTheUsageLineLeavesRoomForAPost(t *testing.T) {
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

// TestUsageLineGivesWay (#280): as the line narrows both reset times go
// first, then it is cut.
func TestUsageLineGivesWay(t *testing.T) {
	t.Parallel()
	s := withUsage(t, allUsage)
	full := len([]rune("effort high · mode – · fast off · 5h 23% →18:00 · 7d 41% →Fri 09:00"))
	assert.Contains(t, usageFrame(s, full+4, 24)[3], "5h 23% →18:00 · 7d 41% →Fri 09:00 │")
	assert.Contains(t, usageFrame(s, full+3, 24)[3], "fast off · 5h 23% · 7d 41% ")
	assert.Contains(t, usageFrame(s, 40, 24)[3], "fast off · 5… │")
}

// TestLimitBands (#280): a limit is green, yellow from 80 and red from 95.
func TestLimitBands(t *testing.T) {
	t.Parallel()
	colour := func(used int) string {
		s := withUsage(t, `{"seven_day":{"used":`+strconv.Itoa(used)+`,"resets_at":"2026-10-16T09:00:00Z"}}`)
		return openingSGR(t, dashboard.Render(dashboard.Frame{Snapshot: s, Now: at}, 120, 24, lightColour()), strconv.Itoa(used)+"%")
	}
	assert.Equal(t, colour(0), colour(79))
	assert.Equal(t, colour(80), colour(94))
	assert.Equal(t, colour(95), colour(100))
	assert.NotEqual(t, colour(79), colour(80))
	assert.NotEqual(t, colour(94), colour(95))
}

// TestUsageLineIsLocalAndClean (#280): a reset is in the dashboard's own time
// zone, and an effort's control characters are spaces.
func TestUsageLineIsLocalAndClean(t *testing.T) {
	t.Parallel()
	s := withUsage(t, allUsage)
	s.Boss.Usage.Effort = "hi\x1bgh"
	now := at.In(time.FixedZone("UTC-6", -6*3600))
	got := dashboard.Render(dashboard.Frame{Snapshot: s, Now: now}, 120, 24, plain)
	assert.Contains(t, got, "effort hi gh")
	assert.Contains(t, got, "5h 23% →12:00 · 7d 41% →Fri 03:00")
}
