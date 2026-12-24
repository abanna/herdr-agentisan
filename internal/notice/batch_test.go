package notice_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

var t0 = time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)

func note(project, subject string, k notice.Kind, text string) notice.Notice {
	return notice.Notice{Project: project, Subject: subject, Kind: k, Text: text}
}

// lines is each message's project and lines.
func lines(ms []notice.Message) map[string][]string {
	out := map[string][]string{}
	for _, m := range ms {
		out[m.Project] = m.Lines
	}
	return out
}

// TestBatcherOneMessagePerTeam: each team's notices go out together, its
// boss's own, oldest first, the teams by name.
func TestBatcherOneMessagePerTeam(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig()})
	b.Add(t0, []notice.Notice{note("ha", "p1", notice.TurnEnded, "a"), note("skills", "p2", notice.Blocked, "b"), note("ha", "p3", notice.Gone, "c")})
	got := b.Flush(t0)
	require.Len(t, got, 2)
	assert.Equal(t, "ha", got[0].Project)
	assert.Equal(t, []string{"a", "c"}, got[0].Lines)
	assert.Equal(t, "a\nc", got[0].Body())
	assert.Equal(t, "skills", got[1].Project)
	assert.Empty(t, b.Flush(t0), "nothing left")
}

// TestBatcherGap: a boss is sent at most one message per gap; what comes
// sooner waits and goes out together, at exactly the gap.
func TestBatcherGap(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig(), Projects: map[string]notice.Config{"fast": {Gap: -time.Second}}})
	b.Add(t0, []notice.Notice{note("ha", "p1", notice.TurnEnded, "a"), note("fast", "p1", notice.TurnEnded, "x")})
	assert.Len(t, b.Flush(t0), 2)

	b.Add(t0.Add(time.Second), []notice.Notice{note("ha", "p1", notice.TurnEnded, "b"), note("fast", "p1", notice.TurnEnded, "y")})
	assert.Equal(t, map[string][]string{"fast": {"y"}}, lines(b.Flush(t0.Add(time.Second))), "a negative gap is none: it sends every flush")
	b.Add(t0.Add(10*time.Second), []notice.Notice{note("ha", "p2", notice.TurnEnded, "c")})
	assert.Empty(t, b.Flush(t0.Add(notice.DefaultGap-time.Nanosecond)), "inside the gap")
	assert.Equal(t, map[string][]string{"ha": {"b", "c"}}, lines(b.Flush(t0.Add(notice.DefaultGap))), "at the gap, together")
	assert.Empty(t, b.Flush(t0.Add(time.Hour)), "and nothing more")
}

// TestBatcherRepeat: a match for the last repeatable notice is dropped
// and acknowledged inside the window. Turn ends and starts never repeat.
func TestBatcherRepeat(t *testing.T) {
	t.Parallel()
	cfg := notice.Config{Repeat: notice.DefaultRepeat}
	b := notice.NewBatcher(notice.Configs{Default: cfg, Projects: map[string]notice.Config{"never": {Repeat: -time.Minute}}})
	acked := 0
	ack := func() { acked++ }
	blocked := func(project, subject string) notice.Notice {
		n := note(project, subject, notice.Blocked, subject+" is blocked")
		n.Ack = ack
		return n
	}
	b.Add(t0, []notice.Notice{blocked("ha", "p1")})
	b.Add(t0.Add(notice.DefaultRepeat-time.Nanosecond), []notice.Notice{
		blocked("ha", "p1"), blocked("ha", "p2"), note("ha", "p1", notice.Gone, "gone"),
		note("ha", "p1", notice.TurnEnded, "t1"), note("ha", "p1", notice.TurnEnded, "t2"),
		note("ha", "ha", notice.Started, "s"), note("ha", "ha", notice.Started, "s"),
		note("ha", "p1", notice.CtxHard, "h"), note("ha", "p1", notice.CtxHard, "h"),
		blocked("never", "p1"), blocked("never", "p1"),
	})
	assert.Equal(t, 1, acked, "the repeat is acknowledged as it is dropped")
	got := lines(b.Flush(t0.Add(notice.DefaultRepeat - time.Nanosecond)))
	assert.Equal(t, []string{"p1 is blocked", "p2 is blocked", "gone", "t1", "t2", "s", "s", "h", "h"}, got["ha"],
		"a turn's end, a start and a context level are never repeats")
	assert.Equal(t, []string{"p1 is blocked", "p1 is blocked"}, got["never"], "a repeat of 0 or less drops nothing")

	b.Add(t0.Add(notice.DefaultRepeat), []notice.Notice{blocked("ha", "p1")})
	assert.Equal(t, []string{"p1 is blocked"}, lines(b.Flush(t0.Add(notice.DefaultRepeat)))["ha"], "at the window's end it is let through")
}

func TestBatcherStatusChanges(t *testing.T) {
	t.Parallel()
	working := agentPane("w1:p1", "a", team.StatusWorking)
	blocked := agentPane("w1:p1", "a", team.StatusBlocked)
	unknown := agentPane("w1:p1", "a", team.StatusUnknown)
	next := agentPane("w1:p1", "b", team.StatusWorking)
	shell := team.Worker{ID: "w1:p1", Pane: team.Pane{ID: "w1:p1", Status: team.StatusUnknown}}
	for name, tc := range map[string]struct {
		polls []team.Worker
		want  []string
	}{
		"blocked again": {
			[]team.Worker{blocked, working, blocked},
			[]string{"a is blocked", "a is no longer blocked", "a is blocked"},
		},
		"second block ends": {
			[]team.Worker{blocked, working, blocked, working},
			[]string{"a is blocked", "a is no longer blocked", "a is blocked", "a is no longer blocked"},
		},
		"blocked after reported unknown": {
			[]team.Worker{blocked, unknown, unknown, blocked},
			[]string{"a is blocked", "a's status is unknown", "a is blocked"},
		},
		"one unknown poll does not end a block": {
			[]team.Worker{blocked, unknown, blocked},
			[]string{"a is blocked"},
		},
		"two agents exit the same pane": {
			[]team.Worker{shell, next, shell},
			[]string{"a's agent exited (pane w1:p1)", "b's agent exited (pane w1:p1)"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := notice.NewWatch()
			w.Observe(teamOf(nil, working), nil, true)
			b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig()})
			var got []string
			for i, p := range tc.polls {
				now := t0.Add(time.Duration(i) * 3 * time.Second)
				b.Add(now, w.Observe(teamOf(nil, p), nil, true))
				got = append(got, lines(b.Flush(now))["ha"]...)
			}
			got = append(got, lines(b.Flush(t0.Add(notice.DefaultGap)))["ha"]...)
			assert.Equal(t, tc.want, got)
		})
	}
}

// Only an accepted repeatable notice for this project and pane replaces
// its last one, even when the first worker returns before the next flush.
func TestBatcherLastWorkerPerPane(t *testing.T) {
	t.Parallel()
	cfg := notice.DefaultConfig()
	cfg.Skip = map[notice.Kind]bool{notice.Unknown: true}
	b := notice.NewBatcher(notice.Configs{Default: cfg})
	a, other := about("a", notice.Gone), about("b", notice.Gone)
	other.Subject = a.Subject
	elsewhere := other
	elsewhere.Project = "other"
	b.Add(t0, []notice.Notice{
		a, elsewhere, about("b", notice.Blocked), about("a", notice.TurnEnded),
		about("a", notice.Unknown), a, other, other, a,
	})
	assert.Equal(t, map[string][]string{
		"ha":    {"a gone", "b blocked", "a turn_ended", "b gone", "a gone"},
		"other": {"b gone"},
	}, lines(b.Flush(t0)))
}

func TestBatcherFlippingWorker(t *testing.T) {
	t.Parallel()
	w := notice.NewWatch()
	w.Observe(teamOf(nil, agentPane("w1:p1", "a", team.StatusWorking)), nil, false)
	b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig()})
	var messages, delivered int
	for i := range 100 { // Five minutes at one poll every three seconds.
		now := t0.Add(time.Duration(i) * 3 * time.Second)
		status := team.StatusBlocked
		if i%2 == 1 {
			status = team.StatusWorking
		}
		b.Add(now, w.Observe(teamOf(nil, agentPane("w1:p1", "a", status)), nil, false))
		for _, m := range b.Flush(now) {
			messages++
			delivered += len(m.Lines)
			assert.LessOrEqual(t, len(m.Lines), 10)
		}
	}
	assert.Equal(t, 10, messages)
	assert.Equal(t, 91, delivered, "one at 0 s and ten per gap through 270 s")
	assert.Len(t, lines(b.Flush(t0.Add(5 * time.Minute)))["ha"], 9, "the rest wait until 300 s")
}

// TestBatcherSkip drops and acknowledges the kinds a team skips, except the
// context ceiling, which always goes (D7).
func TestBatcherSkip(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig(), Projects: map[string]notice.Config{
		"ha": {Skip: map[notice.Kind]bool{notice.TurnEnded: true, notice.CtxSoft: true, notice.CtxCeiling: true}},
	}})
	acked := false
	n := note("ha", "p1", notice.TurnEnded, "t")
	n.Ack = func() { acked = true }
	b.Add(t0, []notice.Notice{
		n, note("ha", "p1", notice.Blocked, "b"), note("other", "p1", notice.TurnEnded, "t"),
		note("ha", "p1", notice.CtxSoft, "soft"), note("ha", "p1", notice.CtxCeiling, "ceiling"),
	})
	assert.True(t, acked)
	assert.Equal(t, map[string][]string{"ha": {"b", "ceiling"}, "other": {"t"}}, lines(b.Flush(t0)))
}

// TestKindRules: which kinds a team can skip and which repeat. Kind is
// open: a kind no source here sends is paced like blocked.
func TestKindRules(t *testing.T) {
	t.Parallel()
	for _, k := range notice.Kinds {
		assert.Equal(t, k != notice.CtxCeiling, k.Skippable(), "%s skippable", k)
	}
	repeats := map[notice.Kind]bool{notice.Blocked: true, notice.Unblocked: true, notice.Unknown: true, notice.Gone: true, "a_new_source": true}
	for _, k := range append(notice.Kinds, "a_new_source") {
		assert.Equal(t, repeats[k], k.Repeats(), "%s repeats", k)
	}
	assert.True(t, notice.Kind("a_new_source").Skippable())
}

// TestBatcherSettle: a message's notices are acknowledged when the caller
// settles it, once each, and not before.
func TestBatcherSettle(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{})
	acks := map[string]int{}
	add := func(text string) notice.Notice {
		n := note("ha", text, notice.Blocked, text)
		n.Ack = func() { acks[text]++ }
		return n
	}
	b.Add(t0, []notice.Notice{add("a"), note("ha", "b", notice.Blocked, "b"), add("c")})
	got := b.Flush(t0)
	require.Len(t, got, 1)
	assert.Empty(t, acks, "not before the sink accepts")
	got[0].Settle(len(got[0].Lines))
	assert.Equal(t, map[string]int{"a": 1, "c": 1}, acks)
}

// TestMessageSettlesTheLinesItKept (NERD-5533): a sink keeps a message's
// newest lines; Kept counts them in the body the inbox committed, and Settle
// acknowledges those alone, by position, so a line with no acknowledgement
// still holds its place.
func TestMessageSettlesTheLinesItKept(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{})
	var acked []string
	add := func(text string) notice.Notice {
		n := note("ha", text, notice.Blocked, text)
		n.Ack = func() { acked = append(acked, text) }
		return n
	}
	b.Add(t0, []notice.Notice{add("a"), note("ha", "b", notice.Blocked, "b"), add("c")})
	got := b.Flush(t0)
	require.Len(t, got, 1)
	m := got[0]
	body, ok := m.AppendTo("")
	require.True(t, ok)
	assert.Equal(t, 3, m.Kept(body), "nothing cut")
	assert.Equal(t, 2, m.Kept("[agentisan] notices (1 earlier dropped):\nb\nc"), "the header cut a")
	assert.Equal(t, 3, m.Kept("[agentisan] notices:\nolder\nold\na\nb\nc"), "an append: only m's own lines count")
	assert.Equal(t, 0, m.Kept(""), "an empty body keeps none")
	m.Settle(2)
	assert.Equal(t, []string{"c"}, acked, "b holds its place: a is not settled")
	acked = nil
	m.Settle(0)
	m.Settle(-1)
	assert.Empty(t, acked, "none: zero, or below")
	m.Settle(4)
	assert.Equal(t, []string{"a", "c"}, acked, "one past every line: each once")
	assert.Equal(t, 0, notice.Message{}.Kept("[agentisan] notices:\nx"), "a message with no lines keeps none")
	assert.NotPanics(t, func() { notice.Message{Lines: []string{"x"}}.Settle(1) }, "a message built without acks settles nothing")
}

// TestBatcherCapsTheBody: a body never passes the inbox's cap. The oldest
// notices are cut, unacknowledged, and the body says how many.
func TestBatcherCapsTheBody(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{})
	acked := 0
	line := strings.Repeat("x", notice.MaxLine-4)
	var ns []notice.Notice
	for i := range 40 {
		n := note("ha", string(rune('a'+i)), notice.TurnEnded, line[:len(line)-2]+string(rune('A'+i%26))+string(rune('a'+i%26)))
		n.Ack = func() { acked++ }
		ns = append(ns, n)
	}
	b.Add(t0, ns)
	got := b.Flush(t0)
	require.Len(t, got, 1)
	m := got[0]
	assert.LessOrEqual(t, len(m.Body()), notice.MaxBody)
	assert.Greater(t, m.Dropped, 0)
	assert.Equal(t, 40, m.Dropped+len(m.Lines))
	assert.True(t, strings.HasPrefix(m.Body(), "("), m.Body()[:40])
	assert.Contains(t, m.Body(), "earlier notices dropped)\n")
	assert.Equal(t, ns[39].Text, m.Lines[len(m.Lines)-1], "the newest stays")
	m.Settle(len(m.Lines))
	assert.Equal(t, len(m.Lines), acked, "a cut notice is not acknowledged")
}

// TestBatcherCutsALine: a line past MaxLine is cut on a rune boundary with
// "…", and invalid UTF-8 is replaced, so every line is valid text.
func TestBatcherCutsALine(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		text string
		want func(t *testing.T, got string)
	}{
		"at the cap, whole": {strings.Repeat("a", notice.MaxLine), func(t *testing.T, got string) {
			t.Helper()
			assert.Equal(t, strings.Repeat("a", notice.MaxLine), got)
		}},
		"one past the cap": {strings.Repeat("a", notice.MaxLine+1), func(t *testing.T, got string) {
			t.Helper()
			assert.Equal(t, strings.Repeat("a", notice.MaxLine-3)+"…", got)
		}},
		"a rune across the cut": {strings.Repeat("é", notice.MaxLine), func(t *testing.T, got string) {
			t.Helper()
			assert.LessOrEqual(t, len(got), notice.MaxLine)
			assert.True(t, utf8.ValidString(got))
			assert.True(t, strings.HasSuffix(got, "é…"))
		}},
		"invalid UTF-8": {"a\xffb", func(t *testing.T, got string) {
			t.Helper()
			assert.Equal(t, "a�b", got)
		}},
		"empty": {"", func(t *testing.T, got string) {
			t.Helper()
			assert.Empty(t, got)
		}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := notice.NewBatcher(notice.Configs{})
			b.Add(t0, []notice.Notice{note("ha", "p", notice.TurnEnded, tc.text)})
			got := b.Flush(t0)
			require.Len(t, got, 1)
			tc.want(t, got[0].Lines[0])
		})
	}
}

// TestConfigsFor: a team without settings of its own gets the default.
func TestConfigsFor(t *testing.T) {
	t.Parallel()
	c := notice.Configs{Default: notice.DefaultConfig(), Projects: map[string]notice.Config{"ha": {Gap: time.Second}}}
	assert.Equal(t, time.Second, c.For("ha").Gap)
	assert.Equal(t, notice.DefaultGap, c.For("skills").Gap)
	assert.Equal(t, notice.DefaultGap, c.For("").Gap)
}

// TestKindsAndCapsMatch: the kinds are the ones the configuration accepts,
// and a body fits the inbox it will be sent to.
func TestKindsAndCapsMatch(t *testing.T) {
	t.Parallel()
	var names []string
	for _, k := range notice.Kinds {
		names = append(names, string(k))
	}
	assert.Equal(t, settings.NoticeKinds, names)
	assert.Equal(t, store.MaxBody, notice.MaxBody)
	assert.Less(t, notice.MaxLine, notice.MaxBody/2)
}

// TestBatcherRepeatAcrossFlushes: the poll flushes after every Add, and a
// repeat is still dropped until its window ends.
func TestBatcherRepeatAcrossFlushes(t *testing.T) {
	t.Parallel()
	b := notice.NewBatcher(notice.Configs{Default: notice.Config{Repeat: notice.DefaultRepeat}})
	blocked := []notice.Notice{note("ha", "p1", notice.Blocked, "p1 is blocked")}
	b.Add(t0, blocked)
	require.Len(t, b.Flush(t0), 1)
	b.Add(t0.Add(time.Minute), blocked)
	assert.Empty(t, b.Flush(t0.Add(time.Minute)), "a repeat a minute later is dropped")
	b.Add(t0.Add(notice.DefaultRepeat), blocked)
	assert.Len(t, b.Flush(t0.Add(notice.DefaultRepeat)), 1, "at the window's end it is let through")
}

// TestBatcherBodyNeverOverTheCap: whatever the lines' length, a message's
// body, its dropped line included, fits MaxBody.
func TestBatcherBodyNeverOverTheCap(t *testing.T) {
	t.Parallel()
	for n := notice.MaxLine - 120; n <= notice.MaxLine; n++ {
		b := notice.NewBatcher(notice.Configs{})
		var ns []notice.Notice
		for i := range 40 {
			ns = append(ns, note("ha", string(rune('a'+i)), notice.TurnEnded, strings.Repeat("x", n)))
		}
		b.Add(t0, ns)
		got := b.Flush(t0)
		require.Len(t, got, 1)
		assert.LessOrEqual(t, len(got[0].Body()), notice.MaxBody, "lines of %d bytes", n)
	}
}

// TestBatcherDropsAMutedWorker (A44): a notice about a muted worker is
// dropped and acknowledged at once, as a skipped one is, and never counts
// as let through for the repeat window, so once the mute ends the same
// notice is told; the ceiling goes all the same.
func TestBatcherDropsAMutedWorker(t *testing.T) {
	t.Parallel()
	mutes := notice.NewMutes()
	_, err := mutes.Mute(muteTeam(), "c2", time.Minute, t0)
	require.NoError(t, err)
	b := notice.NewBatcher(notice.Configs{Default: notice.DefaultConfig()})
	b.Mutes = mutes
	acked := 0
	n := about("c2", notice.Blocked)
	n.Ack = func() { acked++ }
	ceiling := about("c2", notice.CtxCeiling)
	other := about("ha-coder-1", notice.Blocked)
	b.Add(t0, []notice.Notice{n, ceiling, other})
	assert.Equal(t, 1, acked, "the muted notice is settled")
	assert.Equal(t, map[string][]string{"ha": {"c2 ctx_ceiling", "ha-coder-1 blocked"}}, lines(b.Flush(t0)))

	b.Add(t0.Add(time.Minute), []notice.Notice{n})
	assert.Equal(t, map[string][]string{"ha": {"c2 blocked"}}, lines(b.Flush(t0.Add(time.Minute))),
		"the mute ended, and the muted notice was never let through, so it is no repeat")
	assert.Equal(t, 1, acked, "not settled again until its message is")
}
