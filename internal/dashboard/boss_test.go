package dashboard_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// withBoss is full's snapshot with its boss changed by edit.
func withBoss(t *testing.T, edit func(b *snapshot.Boss)) *snapshot.Snapshot {
	t.Helper()
	s := fixture(t, "full")
	require.NotNil(t, s.Boss)
	b := *s.Boss
	edit(&b)
	s.Boss = &b
	return s
}

// bossLineOf is the boss line of a w-wide frame of s, as plain text.
func bossLineOf(t *testing.T, s *snapshot.Snapshot, w int) string {
	t.Helper()
	out := dashboard.Render(dashboard.Frame{Snapshot: s, Now: at, Btop: true}, w, 24, plain)
	return lineWith(t, ansi.Strip(out), "boss ▸")
}

// TestBossLineNamesTheModel (#280): after the boss's status the boss line
// names its model: a Claude id claude-<family>-<major>-<minor> as
// "<family> <major>.<minor>", a bracketed suffix kept; any other id as
// reported, cut to 16 cells; a launch alias with no version as it is; with
// no model, the agent herdr detects; with neither, nothing.
func TestBossLineNamesTheModel(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		model, kind string
		want        string
		// w is the frame's width, 160 when 0; bare empties the item and stage.
		w    int
		bare bool
	}{
		"a Claude id":                       {model: "claude-opus-5-5", want: "◐ working · opus 5.5 · #867 release"},
		"another family":                    {model: "claude-fable-5-2", want: "◐ working · fable 5.2 · #867"},
		"a two-digit version":               {model: "claude-sonnet-10-12", want: "◐ working · sonnet 10.12 · #867"},
		"a Claude id with its context mark": {model: "claude-opus-5-5[1m]", want: "◐ working · opus 5.5[1m] · #867"},
		"a Codex id":                        {model: "gpt-6.3-astra", want: "◐ working · gpt-6.3-astra · #867"},
		"a long id is cut to 16 cells":      {model: "gpt-5.5-codex-max-preview", want: "◐ working · gpt-5.5-codex-m… · #867"},
		"a dated Claude id is as reported":  {model: "claude-opus-4-1-20250805", want: "◐ working · claude-opus-4-1… · #867"},
		"a Claude id with no version":       {model: "claude-opus", want: "◐ working · claude-opus · #867"},
		"an alias":                          {model: "opus", want: "◐ working · opus · #867"},
		"an alias with its context mark":    {model: "opus[1m]", want: "◐ working · opus[1m] · #867"},
		"no model: the agent herdr detects": {kind: "claude", want: "◐ working · claude · #867"},
		"a blank model is none":             {model: "  ", kind: "codex", want: "◐ working · codex · #867"},
		"neither: nothing":                  {want: "◐ working · #867 release"},
		"a model that is no Claude id":      {model: "claude-opus-5-5-", want: "◐ working · claude-opus-5-5- · #867"},
		"an upper-case id is as reported":   {model: "Claude-Opus-5-5", want: "◐ working · Claude-Opus-5-5 · #867"},
		"a prefixed id is as reported":      {model: "my-claude-opus-5-5", want: "◐ working · my-claude-opus-… · #867"},
		"a Claude id with no minor":         {model: "claude-opus-5", want: "◐ working · claude-opus-5 · #867"},
		"wide characters are cut by cells":  {model: "一二三四五六七八九", want: "◐ working · 一二三四五六七… · #867"},
		"no item or stage, at 57": {
			model: "claude-opus-4-1", bare: true, w: 57, want: "◐ working · opus 4.1 · ctx ▓▓░░░░░░ 23%",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := withBoss(t, func(b *snapshot.Boss) {
				b.Model, b.Kind = tc.model, tc.kind
				if tc.bare {
					b.Item, b.Stage = "", ""
				}
			})
			w := tc.w
			if w == 0 {
				w = 160
			}
			l := bossLineOf(t, s, w)
			assert.Contains(t, l, tc.want)
			if tc.bare {
				assert.NotContains(t, l, " up ", "the runtime gives way before the model")
			}
		})
	}
}

// TestBossModelCannotDriveTheTerminal (#280): a model with control bytes is
// drawn cleaned, as every snapshot text is: no escape reaches the frame.
func TestBossModelCannotDriveTheTerminal(t *testing.T) {
	t.Parallel()

	s := withBoss(t, func(b *snapshot.Boss) { b.Model = "claude-opus-5-5\x1b[2J" })
	out := dashboard.Render(dashboard.Frame{Snapshot: s, Now: at}, 160, 24, plain)
	assert.NotContains(t, out, "\x1b")
	assert.Contains(t, lineWith(t, out, "boss ▸"), "◐ working · claude-opus-5-5… · #867")
}

// openingSGR is the parameters of the SGR sequence that opens text in out.
func openingSGR(t *testing.T, out, text string) string {
	t.Helper()
	m := regexp.MustCompile("\x1b\\[([0-9;]*)m" + regexp.QuoteMeta(text)).FindStringSubmatch(out)
	require.NotNil(t, m, "%q is not drawn", text)
	return m[1]
}

// TestBossModelStyle (#280): a model is drawn as text; the agent herdr
// detects, in a model's place, dim, as the overview's model column (A68).
func TestBossModelStyle(t *testing.T) {
	t.Parallel()

	render := func(model, kind string) string {
		s := withBoss(t, func(b *snapshot.Boss) { b.Model, b.Kind = model, kind })
		return dashboard.Render(dashboard.Frame{Snapshot: s, Now: at}, 160, 24, lightColour())
	}
	withModel := render("claude-opus-5-5", "claude")
	dim := openingSGR(t, withModel, " ▸ ")
	assert.NotEqual(t, dim, openingSGR(t, withModel, "opus 5.5"), "a model is not dim")
	assert.NotEqual(t, dim, openingSGR(t, render("gpt-6.3-astra", ""), "gpt-6.3-astra"), "an id as reported is not dim")
	assert.Equal(t, dim, openingSGR(t, render("", "claude"), "claude"), "the agent in its place is dim")
}

// TestBossModelGivesWayAfterTheStage (#280): as the line narrows the runtime
// gives way first, then the stage, then the model, then the item; status
// and ctx stay. Checked at every width from 160 down to 30, for the
// fixture's short item and stage and for a boss's long ones.
func TestBossModelGivesWayAfterTheStage(t *testing.T) {
	t.Parallel()

	long := func(b *snapshot.Boss) {
		b.Model = "claude-opus-4-1"
		b.Item = "NERD-5815 #280 boss section model"
		b.Stage = "plan for #280 written; waiting on the owner"
	}
	for name, s := range map[string]*snapshot.Snapshot{
		"short": withBoss(t, func(*snapshot.Boss) {}),
		"long":  withBoss(t, long),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var modelAlone, itemAlone bool
			for w := 160; w >= 30; w-- {
				l := bossLineOf(t, s, w)
				up := strings.Contains(l, " · up ")
				stage := strings.Contains(l, "review") || strings.Contains(l, "plan for")
				model := strings.Contains(l, "opus 4.1")
				item := strings.Contains(l, "#867") || strings.Contains(l, "NERD-5815")
				label := fmt.Sprintf("width %d: %q", w, l)
				assert.True(t, !up || stage, "the runtime outlived the stage: "+label)
				assert.True(t, !stage || model, "the stage outlived the model: "+label)
				assert.True(t, !model || item, "the model outlived the item: "+label)
				assert.Contains(t, l, "◐ working", label)
				modelAlone = modelAlone || (model && !stage)
				itemAlone = itemAlone || (item && !model)
			}
			assert.True(t, modelAlone, "some width keeps the model without the stage")
			assert.True(t, itemAlone, "some width keeps the item without the model")
		})
	}

	short := withBoss(t, func(*snapshot.Boss) {})
	assert.Contains(t, bossLineOf(t, short, 120), "◐ working · opus 4.1 · #867 release · review · ctx ▓▓░░░░░░ 23% · up 2h14m")
	assert.Contains(t, bossLineOf(t, short, 97), "◐ working · opus 4.1 · #867 release · review · ctx ▓▓░░░░░░ 23% · up 2h14m")
	assert.Contains(t, bossLineOf(t, short, 80), "◐ working · opus 4.1 · #867 release · ctx ▓▓░░░░░░ 23%")
	longS := withBoss(t, long)
	at120 := bossLineOf(t, longS, 120)
	assert.Contains(t, at120, "◐ working · opus 4.1 · NERD-5815 #280 boss sec… · plan for #280 written; waiting … · ctx")
	assert.NotContains(t, at120, " · up ")
	assert.Contains(t, bossLineOf(t, longS, 97), "◐ working · opus 4.1 · NERD-5815 #280 boss sec… · ctx")
}

// TestNoBossDrawsNoModel (#280): with no boss the line reads
// "boss ▸ not found", and names no model. The dashboard only knows that no
// agent was found, not that none runs (#354).
func TestNoBossDrawsNoModel(t *testing.T) {
	t.Parallel()

	s := fixture(t, "full")
	s.Boss = nil
	l := bossLineOf(t, s, 120)
	assert.Contains(t, l, "boss ▸ not found")
	assert.NotContains(t, l, "·")
	// Narrow too, the words and the clock stay whole.
	assert.Regexp(t, `boss ▸ not found +17:19 │`, bossLineOf(t, s, 28))
}
