package dashboard_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// at is the frame clock in every test. It is UTC and formatted as given, so a
// golden does not depend on the machine's timezone.
var at = time.Date(2026, 10, 9, 17, 19, 0, 0, time.UTC)

// plain renders text only: NoTTY strips colour AND attributes, so a golden
// holds exactly what a reader sees, and nothing a terminal interprets.
var plain = dashboard.Options{Profile: colorprofile.NoTTY}

// attrs keeps text attributes and drops colour, as in a NO_COLOR terminal.
var attrs = dashboard.Options{Profile: colorprofile.ASCII}

// fullColour keeps every colour and attribute, for tests that compare
// styles.
var fullColour = dashboard.Options{Profile: colorprofile.TrueColor}

// fixtures are every snapshot in testdata.
var fixtures = []string{"full", "empty", "blocked", "crowd", "wide", "group", "shells", "aged", "held", "codex", "usage", "limits"}

// fixture loads testdata/<name>.json through the same source the CLI uses.
func fixture(t *testing.T, name string) *snapshot.Snapshot {
	t.Helper()
	s, err := snapshot.FileSource{Path: filepath.Join("testdata", name+".json")}.Snapshot(t.Context())
	require.NoError(t, err)
	return &s
}

// groupsOf returns the groups as the dashboard shows them: in the snapshot's
// order.
func groupsOf(s *snapshot.Snapshot) []snapshot.Group {
	return s.Groups
}

// selections is every agent of s, in the order the dashboard shows them.
func selections(s *snapshot.Snapshot) []dashboard.Selection {
	var out []dashboard.Selection
	for g, grp := range groupsOf(s) {
		for a := range grp.Agents {
			out = append(out, dashboard.Selection{Group: g, Agent: a})
		}
	}
	return out
}

// TestRenderGolden pins whole frames. Regenerate with
// `go test ./internal/dashboard/ -update` (this package only: -update is a
// flag of the golden package, unknown to every other test binary), then read
// every changed golden: -update makes anything pass.
func TestRenderGolden(t *testing.T) {
	t.Parallel()

	frame := func(name string, sel dashboard.Selection, btop bool) func(t *testing.T) dashboard.Frame {
		return func(t *testing.T) dashboard.Frame {
			t.Helper()
			return dashboard.Frame{Snapshot: fixture(t, name), Selection: sel, Now: at, Btop: btop}
		}
	}
	// pressed is full's frame on a w x h model after ks, as the model
	// draws it, with the btop button.
	pressed := func(w, h int, ks ...tea.KeyPressMsg) func(t *testing.T) dashboard.Frame {
		return func(t *testing.T) dashboard.Frame {
			t.Helper()
			src := &script{steps: []func() (snapshot.Snapshot, error){serve(fixture(t, "full"))}}
			m := started(t, config(src, nil), w, h)
			m, _ = press(t, m, ks...)
			f := m.Frame()
			f.Btop = true
			return f
		}
	}
	first := dashboard.Selection{}
	tests := map[string]struct {
		frame func(t *testing.T) dashboard.Frame
		w, h  int
	}{
		"full_80x24":  {frame: frame("full", first, true), w: 80, h: 24},
		"full_120x40": {frame: frame("full", first, true), w: 120, h: 40},
		"full_200x60": {frame: frame("full", first, true), w: 200, h: 60},
		// Narrow: time, stage and item have dropped, right to left.
		"full_50x30": {frame: frame("full", first, true), w: 50, h: 30},
		// Short: the header loses its box and the gap.
		"full_80x8": {frame: frame("full", first, true), w: 80, h: 8},
		// Overflow: the selection is low in the list, so the groups scroll.
		"full_selected_clerk_80x24":  {frame: frame("full", dashboard.Selection{Group: 5}, true), w: 80, h: 24},
		"crowd_selected_pee20_80x24": {frame: frame("crowd", dashboard.Selection{Agent: 19}, true), w: 80, h: 24},
		"crowd_120x40":               {frame: frame("crowd", first, true), w: 120, h: 40},
		"blocked_80x24":              {frame: frame("blocked", first, true), w: 80, h: 24},
		"blocked_120x40":             {frame: frame("blocked", first, true), w: 120, h: 40},
		"empty_80x24":                {frame: frame("empty", first, true), w: 80, h: 24},
		"wide_120x40":                {frame: frame("wide", first, true), w: 120, h: 40},
		// A team running Claude and gpt- models (A58): each gpt- model draws
		// as its word and version, sol6.1 beside sol6 and sol5.6, at 97
		// cells, the user's portrait pane, and on a narrow screen.
		"codex_97x40": {frame: frame("codex", first, true), w: 97, h: 40},
		"codex_80x24": {frame: frame("codex", first, true), w: 80, h: 24},
		// Plain shells draw ▸ (ADR-001 A38); a shell with a handoff stays ⟳,
		// and an unnamed agent stays ?.
		"shells_80x24":  {frame: frame("shells", first, true), w: 80, h: 24},
		"shells_120x40": {frame: frame("shells", first, true), w: 120, h: 40},
		// Stale stages (ADR-001 A42): the time column says how long ago one
		// was reported, "3h05m ago", or "stale" when no report gave a
		// time; a current stage keeps its time in it.
		"aged_80x24": {frame: frame("aged", first, true), w: 80, h: 24},
		// Too narrow for the time column: the words move into the stage
		// cell, " · 1d00h ago", or " · stale" for room, or the time alone.
		"aged_68x12": {frame: frame("aged", first, true), w: 68, h: 12},
		"aged_64x12": {frame: frame("aged", first, true), w: 64, h: 12},
		"aged_60x12": {frame: frame("aged", first, true), w: 60, h: 12},
		// A slot a hold keeps (ADR-001 A40): out of the denominator, and
		// said, "slots 1/2 (1 held)".
		"held_80x24":  {frame: frame("held", first, true), w: 80, h: 24},
		"held_120x40": {frame: frame("held", first, true), w: 120, h: 40},
		// The boss's third line (#280): all of it reported, at both sizes,
		// and the limits at the first yellow and the first red.
		"usage_120x40":  {frame: frame("usage", first, true), w: 120, h: 40},
		"usage_80x24":   {frame: frame("usage", first, true), w: 80, h: 24},
		"limits_120x40": {frame: frame("limits", first, true), w: 120, h: 40},
		// A snapshot 42 s older than the clock: the footer says so.
		"stale_80x24": {
			frame: func(t *testing.T) dashboard.Frame {
				t.Helper()
				return dashboard.Frame{Snapshot: fixture(t, "full"), Now: at.Add(42 * time.Second), Btop: true}
			},
			w: 80, h: 24,
		},
		"waiting_80x24": {
			frame: func(*testing.T) dashboard.Frame { return dashboard.Frame{Now: at, Btop: true} }, w: 80, h: 24,
		},
		// No team where the dashboard runs (A24): no board, and the footer
		// says why.
		"no_team_here_80x24": {
			frame: func(*testing.T) dashboard.Frame {
				return dashboard.Frame{Now: at, Btop: true, NoTeam: dashboard.ErrNotATeamsWorkspace, Errors: []error{errors.New("this workspace (w9) is not a team's; pass --project")}}
			},
			w: 80, h: 24,
		},
		// The cursor on a group's title (#279): ▸ in its top border, and the
		// footer says Enter opens the group.
		"full_title_coders_120x40":  {frame: pressed(120, 40, keyUp), w: 120, h: 40},
		"full_title_precheck_80x24": {frame: pressed(80, 24, repeat(keyDown, 9)...), w: 80, h: 24},
		// The git view (#278): the PRs and the issues, the first PR
		// selected, at both sizes, and with no repo and no PRs reported.
		"git_120x40": {frame: pressed(120, 40, keyG), w: 120, h: 40},
		"git_80x24":  {frame: pressed(80, 24, keyG), w: 80, h: 24},
		"git_norepo_80x24": {
			frame: func(t *testing.T) dashboard.Frame {
				t.Helper()
				f := pressed(80, 24, keyG)(t)
				p := *f.Snapshot.Project
				p.GitHub = ""
				f.Snapshot = &snapshot.Snapshot{V: f.Snapshot.V, At: f.Snapshot.At, Team: f.Snapshot.Team, Project: &p, Boss: f.Snapshot.Boss, Groups: f.Snapshot.Groups}
				return f
			},
			w: 80, h: 24,
		},
		"git_noprs_80x24": {
			frame: func(t *testing.T) dashboard.Frame {
				t.Helper()
				f := pressed(80, 24, keyG)(t)
				p := *f.Snapshot.Project
				p.PRs = []snapshot.PR{}
				f.Snapshot = &snapshot.Snapshot{V: f.Snapshot.V, At: f.Snapshot.At, Team: f.Snapshot.Team, Project: &p, Boss: f.Snapshot.Boss, Groups: f.Snapshot.Groups}
				return f
			},
			w: 80, h: 24,
		},
		"help_80x24": {
			frame: func(t *testing.T) dashboard.Frame {
				t.Helper()
				return dashboard.Frame{Snapshot: fixture(t, "full"), Now: at, Help: true, Btop: true}
			},
			w: 80, h: 24,
		},
		// No socket: no btop button, no btop hint, and the footer says why.
		"footer_notes_80x24": {
			frame: func(t *testing.T) dashboard.Frame {
				t.Helper()
				return dashboard.Frame{
					Snapshot: fixture(t, "full"), Now: at,
					Note:   "focus off: HERDR_SOCKET_PATH is not set",
					Errors: []error{errors.New("snapshot: snapshot source is unavailable")},
				}
			},
			w: 80, h: 24,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The trailing newline matches what end-of-file tooling expects
			// of a text file, so a golden never differs by its last byte.
			checkFrameGolden(t, tc.frame(t), tc.w, tc.h)
		})
	}
}

// sizes are the w x h frames both sweeps draw, every fixture with and
// without help and the btop button, the selection first and last. They are
// not every size: a frame passes checkFrame unless an index or a count goes
// out of range, or Render's last cut and trim are broken, so the sweep draws
// the sizes on each side of the renderer's thresholds and leaves the layout
// between them to the goldens.
//
// Every width is drawn at the low heights, where the header changes form:
// one line from 1, the footer from 2, two bare lines from 4, the box from
// boxedHeight 9, the boss's third line in it from 11, the help box cut by the
// canvas below 17. The widths cross
// the columns' fit (1 to 4 has no row text, 5 the first), the boss line's
// room (12), the btop button (24 boxed), the state, model, item and stage
// columns as each fixture's names allow (30 to 68), the help box's width
// (45 is flush), and twoColumns (110) and the project line's full PRs with
// the button (130).
//
// The high heights add a group view's agent box whole on screen (15, or 16
// under a description), the help box whole in the canvas (17) and inside
// the groups (24), and the groups shorter than the room, which each fixture
// reaches at its own height (15 to 40). They are drawn at the widths whose
// lines change with height: 1, where a box's corners are cut, and 2 and 3,
// where its side borders are; 5, the first cell of text; the button (24),
// the help box flush (45), one column (80) and two (110). Width 4 is left
// out: its lines are a box's borders with nothing between them, neither
// cut as at 3 nor holding text as at 5, and the low heights draw it.
var sizes = sweepSizes(
	[]int{1, 2, 3, 4, 5, 8, 12, 20, 24, 30, 34, 40, 45, 50, 60, 68, 80, 110, 130},
	[]int{1, 2, 3, 4, 5, 8, 9, 11},
	[]int{1, 2, 3, 5, 24, 45, 80, 110},
	[]int{15, 16, 17, 24, 40},
)

// huge are a terminal's 16-bit limits, one side at a time. The tall one is
// drawn for every frame the sweeps draw. The wide one, thirty lines of 65535
// cells, costs about a hundred times as much under -race, so it is drawn
// only for the frames that take a path of their own there: wideFixtures and
// wideGroups.
var huge = [][2]int{{65535, 30}, {80, 65535}}

// wideFixtures are the overviews drawn at huge's wide size: no snapshot; a
// snapshot with no groups, boss or project; groups with no boss or project;
// and groups with both.
var wideFixtures = []string{"no snapshot", "empty", "blocked", "full"}

// wideGroups are the group views drawn at huge's wide size, by fixture:
// full's coders has a description and nine agents (two columns of boxes, a
// ready badge, a blocked border), its qa one agent (one box the whole
// width), and group's research none (no box).
var wideGroups = map[string][]string{"full": {"coders", "qa"}, "group": {"research"}}

// wideSize reports whether size is huge's wide size.
func wideSize(size [2]int) bool {
	return size[0] > size[1]
}

// sweepSizes is every width at every low height, then every high width at
// every high height.
func sweepSizes(widths, low, highWidths, high []int) [][2]int {
	out := make([][2]int, 0, len(widths)*len(low)+len(highWidths)*len(high))
	for _, w := range widths {
		for _, h := range low {
			out = append(out, [2]int{w, h})
		}
	}
	for _, w := range highWidths {
		for _, h := range high {
			out = append(out, [2]int{w, h})
		}
	}
	return out
}

// checkFrame fails unless frame is exactly h lines, none wider than w and
// none ending in a space, so bubbletea never wraps or scrolls it.
func checkFrame(t *testing.T, frame string, w, h int, label string) bool {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) != h {
		t.Errorf("%s: %d lines, want %d", label, len(lines), h)
		return false
	}
	for i, l := range lines {
		if ansi.StringWidth(l) > w {
			t.Errorf("%s: line %d is %d wide: %q", label, i, ansi.StringWidth(l), l)
			return false
		}
		if strings.TrimRight(l, " ") != l {
			t.Errorf("%s: line %d has trailing spaces: %q", label, i, l)
			return false
		}
	}
	return true
}

// TestRenderFillsTheFrameExactly: whatever the size, a frame is exactly h
// lines and no line is wider than the terminal.
func TestRenderFillsTheFrameExactly(t *testing.T) {
	t.Parallel()

	for _, name := range append([]string{"no snapshot"}, fixtures...) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var snap *snapshot.Snapshot
			sels := []dashboard.Selection{{}}
			if name != "no snapshot" {
				snap = fixture(t, name)
				if all := selections(snap); len(all) > 0 {
					sels = append(sels, all[len(all)-1])
				}
				// The last group's title (#279): its pointer cut with the
				// title at every width, scrolled to the end.
				sels = append(sels, dashboard.Selection{Group: len(snap.Groups) - 1, Title: true})
			}
			frame := func(sel dashboard.Selection, on bool) dashboard.Frame {
				return dashboard.Frame{
					Snapshot: snap, Selection: sel, Now: at, Help: on, Btop: on,
					Note: "focus off", Errors: []error{errors.New(strings.Repeat("a long error ", 20))},
				}
			}
			for _, size := range sizes {
				w, h := size[0], size[1]
				for _, sel := range sels {
					for _, on := range []bool{false, true} {
						label := fmt.Sprintf("%dx%d sel=%+v help,btop=%v", w, h, sel, on)
						if !checkFrame(t, dashboard.Render(frame(sel, on), w, h, plain), w, h, label) {
							return
						}
					}
				}
			}
			for _, size := range huge {
				if wideSize(size) && !slices.Contains(wideFixtures, name) {
					continue
				}
				checkFrame(t, dashboard.Render(frame(sels[len(sels)-1], true), size[0], size[1], plain), size[0], size[1], fmt.Sprint(size))
			}
		})
	}
}

func TestRenderNothingWithoutASize(t *testing.T) {
	t.Parallel()

	for _, size := range [][2]int{{0, 24}, {80, 0}, {-1, -1}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at}, size[0], size[1], plain))
		})
	}
}

// sgr matches one SGR sequence and captures its parameters.
var sgr = regexp.MustCompile(`\x1b\[([0-9;:]*)m`)

// selectedLine returns the one line marked as selected in monochrome.
func selectedLine(t *testing.T, frame string) string {
	t.Helper()
	var found []string
	for line := range strings.SplitSeq(ansi.Strip(frame), "\n") {
		if strings.Contains(line, "│▸") || strings.Contains(line, "╭▸") {
			found = append(found, line)
		}
	}
	require.Len(t, found, 1, "exactly one line must show the selection pointer")
	return found[0]
}

func hasParam(params, want string) bool {
	for p := range strings.SplitSeq(params, ";") {
		if p == want {
			return true
		}
	}
	return false
}

// TestRenderKeepsTheSelectionVisible: whichever agent is selected, whatever
// the previous scroll and however short the terminal, the selected agent's
// row is on screen, and it is the only row with the selection pointer.
func TestRenderKeepsTheSelectionVisible(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"full", "crowd", "blocked", "wide"} {
		for _, size := range [][2]int{{80, 24}, {120, 40}, {80, 14}, {60, 15}, {40, 10}, {200, 12}, {80, 9}, {80, 8}, {80, 4}} {
			t.Run(fmt.Sprintf("%s_%dx%d", name, size[0], size[1]), func(t *testing.T) {
				t.Parallel()
				snap := fixture(t, name)
				for _, sel := range selections(snap) {
					agent := groupsOf(snap)[sel.Group].Agents[sel.Agent]
					for _, scroll := range []int{0, 7, -5, 1 << 30} {
						f := dashboard.Frame{Snapshot: snap, Selection: sel, Scroll: scroll, Now: at, Btop: true}
						line := selectedLine(t, dashboard.Render(f, size[0], size[1], attrs))
						assert.Contains(t, line, agent.Name, "selection %+v, scroll %d", sel, scroll)
					}
				}
			})
		}
	}
}

// lines is frame split into lines.
func lines(frame string) []string {
	return strings.Split(frame, "\n")
}

// lineWith returns the first line of frame holding s.
func lineWith(t *testing.T, frame, s string) string {
	t.Helper()
	for _, l := range lines(frame) {
		if strings.Contains(l, s) {
			return l
		}
	}
	require.Failf(t, "not on screen", "%q in\n%s", s, frame)
	return ""
}

// TestRenderLayout: the header is a box across the terminal, one blank line
// separates it from the groups, and the groups stack under it, each a box
// as wide as the terminal and sized for its rows, in display order.
func TestRenderLayout(t *testing.T) {
	t.Parallel()

	out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at, Btop: true}, 120, 44, plain)
	ls := lines(out)
	assert.Equal(t, "╭"+strings.Repeat("─", 118)+"╮", ls[0])
	assert.True(t, strings.HasPrefix(ls[1], "│ agentisan · PRs "), ls[1])
	assert.True(t, strings.HasPrefix(ls[2], "│ boss ▸ "), ls[2])
	assert.True(t, strings.HasPrefix(ls[3], "│ effort "), ls[3])
	assert.Equal(t, "╰"+strings.Repeat("─", 118)+"╯", ls[4])
	assert.Empty(t, ls[5], "one blank line between the header and the groups")
	assert.True(t, strings.HasPrefix(ls[6], "╭─ CODERS · 9 "), ls[6])
	assert.Equal(t, "│ write the code"+strings.Repeat(" ", 102)+" │", ls[7], "the description follows the title")

	// The boxes stack with no gap and no stretching: each bottom border is
	// followed at once by the next group's top.
	var tops []string
	for i, l := range ls {
		if strings.HasPrefix(l, "╭─ ") {
			tops = append(tops, strings.Fields(l)[1])
			assert.True(t, strings.HasPrefix(ls[i-1], "╰") || i == 6, "line %d: a box follows a box", i)
		}
		if strings.HasPrefix(l, "╭") || strings.HasPrefix(l, "╰") || strings.HasPrefix(l, "│") {
			assert.Equal(t, 120, ansi.StringWidth(l), "line %d spans the terminal: %q", i, l)
		}
	}
	assert.Equal(t, []string{"CODERS", "PRECHECK", "QA", "CODEX", "RESEARCH", "CLERK"}, tops)
	// 6 header lines, 36 lines of groups including 6 headings, then blank lines.
	assert.True(t, strings.HasPrefix(ls[41], "╰"), ls[41])
	for _, l := range ls[42:43] {
		assert.Empty(t, l)
	}
}

// TestRenderContents: what a frame must and must not show, by scenario.
// want and not are substrings; match are regular expressions.
func TestRenderContents(t *testing.T) {
	t.Parallel()

	from := func(name string, w, h int) func(t *testing.T) (dashboard.Frame, int, int) {
		return func(t *testing.T) (dashboard.Frame, int, int) {
			t.Helper()
			return dashboard.Frame{Snapshot: fixture(t, name), Now: at, Btop: true}, w, h
		}
	}
	of := func(s *snapshot.Snapshot, w, h int) func(*testing.T) (dashboard.Frame, int, int) {
		return func(*testing.T) (dashboard.Frame, int, int) { return dashboard.Frame{Snapshot: s, Now: at}, w, h }
	}
	one := func(team string, a snapshot.Agent) *snapshot.Snapshot {
		return &snapshot.Snapshot{V: 1, Team: team, Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{a}}}}
	}
	working := func(name string, ctx *int) snapshot.Agent {
		return snapshot.Agent{Name: name, Status: snapshot.StatusWorking, Model: "opus", Ctx: ctx}
	}
	withProject := func(p *snapshot.Project) *snapshot.Snapshot {
		return &snapshot.Snapshot{V: 1, Team: "t", Project: p}
	}
	stageAt := func(ts time.Time) *snapshot.Snapshot {
		a := working("x", new(1))
		a.Stage, a.StageStartedAt = "s", &ts
		return one("t", a)
	}
	tests := map[string]struct {
		frame func(t *testing.T) (dashboard.Frame, int, int)
		want  []string
		not   []string
		match []string
	}{
		// The project line: PRs in full where they fit, then compact (no
		// merge state), then a count; issues and slots after them.
		"PRs in full at 200": {
			frame: from("full", 200, 60),
			want:  []string{"│ agentisan · PRs #878 ⏳ blocked  #882 💬 blocked  #884 ✗ dirty  #886 ✓ clean  #887 … behind · issues 14 · slots 2/2 "},
		},
		"PRs compact at 120": {
			frame: from("full", 120, 40),
			want:  []string{"│ agentisan · PRs #878⏳ #882💬 #884✗ #886✓ #887… · issues 14 · slots 2/2 "},
			not:   []string{"#878 ⏳ blocked", "dirty"},
		},
		"PRs counted at 80": {frame: from("full", 80, 24), want: []string{"│ agentisan · PRs 5 · issues 14 · slots 2/2 "}, not: []string{"#878"}},
		"no open PRs":       {frame: from("crowd", 120, 40), want: []string{"│ crowd · PRs none · issues 0 "}, not: []string{"slots"}},
		// Nothing reported, nothing shown: no "PRs ?", no "issues 0".
		"no project shows the name alone": {frame: from("blocked", 120, 40), match: []string{`│ assay +\[ btop \] │`}, not: []string{"PRs", "issues", "slots"}},
		"a colour and slots alone":        {frame: from("wide", 120, 40), want: []string{"チーム​ · slots 0/3 "}, not: []string{"PRs", "issues"}},
		// A held slot leaves the count, and the line says so (A40).
		"a held slot":     {frame: of(withProject(&snapshot.Project{Slots: &snapshot.Slots{Used: 1, Total: 3, Held: 1}}), 80, 24), want: []string{"│ t · slots 1/2 (1 held) "}},
		"every slot held": {frame: of(withProject(&snapshot.Project{Slots: &snapshot.Slots{Total: 2, Held: 2}}), 80, 24), want: []string{"│ t · slots 0/0 (2 held) "}},
		"none held":       {frame: of(withProject(&snapshot.Project{Slots: &snapshot.Slots{Used: 1, Total: 3}}), 80, 24), want: []string{"│ t · slots 1/3 "}, not: []string{"held"}},
		"every PR state has a mark": {
			frame: of(withProject(&snapshot.Project{PRs: []snapshot.PR{
				{Number: 1, CI: snapshot.CIUnknown, Codex: snapshot.CodexUnknown, Merge: snapshot.MergeUnknown},
				{Number: 2, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeDraft},
				{Number: 3, CI: snapshot.CIFailure, Codex: snapshot.CodexFindings, Merge: snapshot.MergeUnstable},
				{Number: 4, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeHasHooks},
			}}), 200, 30),
			want: []string{"PRs #1 ? unknown  #2 ⏳ draft  #3 ✗ unstable  #4 … has_hooks"},
		},
		// Render draws what it is given, validated or not: a colour that is
		// not #rrggbb is no colour, never a broken frame.
		"a colour that is not #rrggbb": {frame: of(withProject(&snapshot.Project{Color: "\x1b[31mred"}), 80, 24), want: []string{"│ t "}, not: []string{"\x1b"}},

		// The boss line: state, model (#280), item, stage, ctx and runtime,
		// the clock on the right. The runtime gives way first, then the
		// stage, before the model.
		"the boss line in full": {
			frame: from("full", 120, 40),
			match: []string{`│ boss ▸ ◐ working · opus 4.1 · #867 release · review · ctx ▓▓░░░░░░ 23% · up 2h14m +17:19 │`},
		},
		"the boss line at 80": {
			frame: from("full", 80, 24),
			match: []string{`│ boss ▸ ◐ working · opus 4.1 · #867 release · ctx ▓▓░░░░░░ 23% +17:19 │`},
			not:   []string{"watchers", "up 2h"},
		},
		"no boss": {frame: from("blocked", 80, 24), match: []string{`│ boss ▸ not running +17:19 │`}},
		// Nothing counts watchers, so the boss line never draws them, even
		// where a fixture carries the v1 key (ADR-001 A38).
		"watchers are never drawn": {frame: from("full", 200, 60), not: []string{"watchers"}},
		"nor a count of none":      {frame: from("crowd", 120, 40), want: []string{"│ boss ▸ ● idle · opus · #900 · plan · ctx "}, not: []string{"watchers", " up "}},
		"a missing ctx is an empty gauge": {
			frame: of(&snapshot.Snapshot{V: 1, Team: "t", Boss: &snapshot.Boss{Agent: snapshot.Agent{Name: "boss", Status: snapshot.StatusIdle}}, Groups: []snapshot.Group{
				{Name: "coders", Agents: []snapshot.Agent{{Name: "pee01", Status: snapshot.StatusIdle, Model: "opus"}}},
			}}, 80, 24),
			want:  []string{"boss ▸ ● idle · ctx ░░░░░░░░ --"},
			match: []string{`│ ● pee01 +idle +opus +░░░░░   -- +│`},
		},

		// Group boxes.
		"a title counts its non-zero statuses": {frame: from("full", 120, 40), want: []string{"╭─ CODERS · 9 ✔1 ◐4 ●2 ⚠1 ⟳1 ─", "╭─ CLERK · 1 ?1 ─", "╭─ QA · 1 ✔1 ─"}},
		"an empty group says so": {
			frame: of(&snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{{Name: "qa"}}}, 80, 24),
			want:  []string{"╭─ QA · 0 ─", "│ no agents "},
		},
		// Render draws what it is given: a status the contract does not
		// know is drawn and counted as unknown.
		"an invalid status counts as unknown": {
			frame: of(one("t", snapshot.Agent{Name: "x", Status: "asleep"}), 80, 24),
			want:  []string{"╭─ G · 1 ?1 ─"},
			match: []string{`│ \? x +unknown `},
			not:   []string{"asleep"},
		},
		// A plain shell is ▸ and "shell", and its title counts it so (ADR-001
		// A38). A shell with a handoff is ready, as $team counts it, and an
		// unnamed agent herdr cannot classify stays unknown.
		"a plain shell": {
			frame: of(one("t", snapshot.Agent{Name: "notes", Unnamed: true, Shell: true, Status: snapshot.StatusUnknown}), 80, 24),
			// The state column is as wide as "shell", not "unknown".
			want: []string{"╭─ G · 1 ▸1 ─", "│ ▸ notes  shell  ░░░░░   -- "},
			not:  []string{"? notes", "?1", "unknown"},
		},
		"a shell with a handoff": {
			frame: of(one("t", snapshot.Agent{Name: "w2:p4", Unnamed: true, Shell: true, Status: snapshot.StatusReady}), 80, 24),
			want:  []string{"╭─ G · 1 ⟳1 ─", "│ ⟳ w2:p4  ready "},
			not:   []string{"▸1", "shell"},
		},
		"an unnamed agent is no shell": {
			frame: of(one("t", snapshot.Agent{Name: "scratch", Unnamed: true, Status: snapshot.StatusUnknown}), 80, 24),
			want:  []string{"╭─ G · 1 ?1 ─", "│ ? scratch  unknown "},
			not:   []string{"▸ scratch", "▸1", "shell"},
		},
		// Render draws what it is given: a shell whose status the contract
		// does not know is still a shell.
		"a shell with an invalid status": {
			frame: of(one("t", snapshot.Agent{Name: "notes", Unnamed: true, Shell: true, Status: "asleep"}), 80, 24),
			want:  []string{"╭─ G · 1 ▸1 ─", "│ ▸ notes  shell "},
		},
		"no groups":       {frame: from("empty", 80, 24), want: []string{"no agents in this team"}, not: []string{"╭─ "}},
		"no snapshot yet": {frame: func(*testing.T) (dashboard.Frame, int, int) { return dashboard.Frame{Now: at}, 80, 24 }, want: []string{"waiting for the daemon…"}, not: []string{"╭─ "}},

		// One dense line per agent: glyph and name, state, model, ctx,
		// item, stage, and time in the stage.
		"an agent row":                {frame: from("full", 120, 40), match: []string{`│ ◐ pee04 +working +opus +▓▓▓░░  61% +NERD-5255 +go-review +3m │`}},
		"a row without item or stage": {frame: from("full", 120, 40), match: []string{`│ ● pee06 +idle +son +▓░░░░  12% +│`}},
		"a stage time in days":        {frame: from("full", 120, 40), match: []string{`✔ pee07 .* merged +2d08h │`}},
		"a stage started now":         {frame: from("full", 120, 40), match: []string{`⟳ pee08 .* handoff read +0m │`}},
		// A stage start after the frame's clock (a clock ahead of the
		// daemon's) is no time at all, never a negative one.
		"a stage start in the future":       {frame: from("full", 120, 40), match: []string{`◐ pee09 .* resolver +│`}},
		"a long stage is cut at its column": {frame: from("full", 80, 24), match: []string{`◐ pee09 .* precheck: tdaddy …  +│`}},
		"the time column aligns":            {frame: of(stageAt(at.Add(-90*time.Minute)), 80, 24), match: []string{`│ ◐ x +working +opus +░░░░░   1% +s +1h30m │`}},
		"a name that exactly fits": {
			frame: of(one("t", working(strings.Repeat("n", 16), nil)), 80, 24),
			want:  []string{"│ ◐ " + strings.Repeat("n", 16) + "  working"},
		},
		"a name one cell past it": {
			frame: of(one("t", working(strings.Repeat("n", 17), nil)), 80, 24),
			want:  []string{"│ ◐ " + strings.Repeat("n", 15) + "…  working"},
		},
		"ctx above 100 fills the gauge": {frame: of(one("t", working("x", new(500))), 80, 24), want: []string{"▓▓▓▓▓ 500%"}},
		"ctx below 0 empties the gauge": {frame: of(one("t", working("x", new(-5))), 80, 24), want: []string{"░░░░░  -5%"}},

		// Snapshot text reaches the terminal: an escape sequence in it must
		// arrive as plain text, never as a control sequence.
		"control characters in snapshot text are neutralised": {
			frame: of(&snapshot.Snapshot{V: 1, Team: "t\x1b[2Jx", Groups: []snapshot.Group{
				{Name: "qa", Description: "d\x07", Agents: []snapshot.Agent{{Name: "a\nb", Status: snapshot.StatusIdle, Stage: "s\x1b]0;pwn\x07"}}},
			}}, 80, 24),
			want: []string{"t [2Jx", "a b", "s ]0;pwn ", "│ d "},
			not:  []string{"\x1b", "\x07"},
		},
		"invalid UTF-8 in text is replaced": {frame: of(one("a\xffb", working("x", nil)), 80, 24), want: []string{"a�b"}},
		"a truncated multibyte is replaced": {frame: of(one("x\xe2\x82", working("x", nil)), 80, 24), want: []string{"x�"}},
		"NUL, CR and CRLF become spaces":    {frame: of(one("a\x00b\rc\r\nd", working("x", nil)), 80, 24), want: []string{"a b c  d"}},
		"empty text fields":                 {frame: of(one("", snapshot.Agent{Name: "x", Status: snapshot.StatusIdle}), 80, 24), match: []string{`│ ● x +idle +░░░░░   -- `}},
		"wide and combining text keeps place": {
			frame: from("wide", 120, 40),
			want:  []string{"エージェント", "👍👍👍", "nfd-é", "日本 ", "とても長い段階名がカードからはみ出します"},
		},
		// Upper-cased as written: the fixture's decomposed é stays two
		// code points, never normalized.
		"a group name is upper-cased": {frame: from("wide", 120, 40), want: []string{"╭─ CAFE\u0301 · 1 ⚠1 ─"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, w, h := tc.frame(t)
			f.Selection = dashboard.Selection{Group: -1}
			out := dashboard.Render(f, w, h, plain)
			for _, s := range tc.want {
				assert.Contains(t, out, s)
			}
			for _, s := range tc.not {
				assert.NotContains(t, out, s)
			}
			for _, re := range tc.match {
				assert.Regexp(t, re, out)
			}
		})
	}
}

// columnsOf names the optional columns drawn in pee04's row of the full
// fixture at width w: state, model, item, stage and time.
func columnsOf(t *testing.T, w int) []string {
	t.Helper()
	out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at}, w, 60, plain)
	// pee04 is the fourth row under the coders' description: found by
	// place, because at the narrowest widths its name is cut too.
	ls := lines(out)
	desc := slices.IndexFunc(ls, func(l string) bool { return strings.HasPrefix(l, "│ write the") })
	require.GreaterOrEqual(t, desc, 0, "at %d:\n%s", w, out)
	first := desc + 1
	if strings.Contains(ls[first], "Ctx") {
		first++
	}
	row := ls[first+3]
	cols := []string{}
	// The stage is at least 8 cells wide, so "go-rev" survives its cut.
	for _, c := range [][2]string{{"state", "working"}, {"model", "opus"}, {"item", "NERD-5255"}, {"stage", "go-rev"}, {"time", " 3m "}} {
		if strings.Contains(row, c[1]) {
			cols = append(cols, c[0])
		}
	}
	assert.Contains(t, row, "◐ p", "glyph and name always stay, at %d", w)
	if w >= 30 {
		assert.Contains(t, row, "61%", "ctx always stays, at %d", w)
	}
	return cols
}

// TestColumnsDropRightToLeft: as the terminal narrows, the optional columns
// drop in a fixed order, time, stage, item, model, state, and never come
// back at a narrower width. Glyph, name and ctx stay.
func TestColumnsDropRightToLeft(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		w    int
		want []string
	}{
		"every column at 80":               {w: 80, want: []string{"state", "model", "item", "stage", "time"}},
		"time drops first":                 {w: 64, want: []string{"state", "model", "item", "stage"}},
		"then the stage":                   {w: 60, want: []string{"state", "model", "item"}},
		"then the item":                    {w: 50, want: []string{"state", "model"}},
		"then the model":                   {w: 40, want: []string{"state"}},
		"then the state: glyph, name, ctx": {w: 34, want: []string{}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, columnsOf(t, tc.w))
		})
	}

	t.Run("never back at a narrower width", func(t *testing.T) {
		t.Parallel()
		order := []string{"state", "model", "item", "stage", "time"}
		prev := order
		for w := 200; w >= 20; w-- {
			cols := columnsOf(t, w)
			assert.Equal(t, order[:len(cols)], cols, "at %d the columns are a prefix of the order", w)
			assert.LessOrEqual(t, len(cols), len(prev), "at %d a column came back", w)
			prev = cols
		}
	})
}

// TestElapsed: the time in a stage, and the boss's runtime, as one short
// token. Not reported, or after the clock, is no time at all.
func TestElapsed(t *testing.T) {
	t.Parallel()

	ago := func(d time.Duration) *time.Time { return new(at.Add(-d)) }
	tests := map[string]struct {
		from *time.Time
		want string
	}{
		"not reported":      {from: nil, want: ""},
		"now":               {from: ago(0), want: "0m"},
		"59 seconds":        {from: ago(59 * time.Second), want: "0m"},
		"60 seconds":        {from: ago(time.Minute), want: "1m"},
		"59m59s":            {from: ago(59*time.Minute + 59*time.Second), want: "59m"},
		"an hour":           {from: ago(time.Hour), want: "1h00m"},
		"23h59m59s":         {from: ago(23*time.Hour + 59*time.Minute + 59*time.Second), want: "23h59m"},
		"24 hours":          {from: ago(24 * time.Hour), want: "1d00h"},
		"99d23h59m":         {from: ago(99*24*time.Hour + 23*time.Hour + 59*time.Minute), want: "99d23h"},
		"100 days":          {from: ago(100 * 24 * time.Hour), want: ">99d"},
		"years":             {from: new(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)), want: ">99d"},
		"the zero time":     {from: new(time.Time{}), want: ">99d"},
		"one second ahead":  {from: ago(-time.Second), want: ""},
		"years ahead":       {from: new(time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)), want: ""},
		"another time zone": {from: new(at.Add(-90 * time.Minute).In(time.FixedZone("UTC+13", 13*3600))), want: "1h30m"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, dashboard.Elapsed(tc.from, at))
		})
	}
	assert.Empty(t, dashboard.Elapsed(ago(time.Hour), time.Time{}), "a zero clock is before every time")
}

// TestRenderScroll: when the groups are taller than the pane they scroll,
// just far enough to keep the selection, its group's title when it is the
// group's first agent and its bottom border when it is the last. The footer
// counts the agents out of view.
func TestRenderScroll(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		sel    dashboard.Selection
		scroll int
		want   []string
		not    []string
		footer string
	}{
		"the first agent: no scroll":             {sel: dashboard.Selection{}, want: []string{"╭─ CODERS", "pee01", "precheck2"}, not: []string{"qa", "codex", "CLERK"}, footer: "↓4"},
		"the last agent: scrolled to the end":    {sel: dashboard.Selection{Group: 5}, want: []string{"╭─ CLERK", "? clerk"}, not: []string{"pee05", "CODERS"}, footer: "↑11"},
		"a kept scroll stays while it can":       {sel: dashboard.Selection{Agent: 8}, scroll: 5, want: []string{"pee03", "pee09", "PRECHECK"}, not: []string{"pee02"}, footer: "↑2 ↓3"},
		"a scroll that hides the selection":      {sel: dashboard.Selection{}, scroll: 9, want: []string{"╭─ CODERS", "pee01"}, footer: "↓4"},
		"a negative scroll is none":              {sel: dashboard.Selection{}, scroll: -3, want: []string{"╭─ CODERS"}, footer: "↓4"},
		"a scroll past the end stops at the end": {sel: dashboard.Selection{Group: 5}, scroll: 1 << 30, want: []string{"╰" + strings.Repeat("─", 78) + "╯"}, footer: "↑11"},
		"a group's first agent shows its title":  {sel: dashboard.Selection{Group: 3}, want: []string{"╭─ CODEX", "Codex review triage"}, not: []string{"│ ◐ pee01"}, footer: "↑6 ↓2"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := dashboard.Frame{Snapshot: fixture(t, "full"), Selection: tc.sel, Scroll: tc.scroll, Now: at}
			out := dashboard.Render(f, 80, 25, plain)
			ls := lines(out)
			body := strings.Join(ls[6:24], "\n")
			for _, s := range tc.want {
				assert.Contains(t, body, s)
			}
			for _, s := range tc.not {
				assert.NotContains(t, body, s)
			}
			assert.True(t, strings.HasSuffix(ls[24], " "+tc.footer), "footer %q", ls[24])
			assert.Equal(t, "", ls[5], "the gap under the header never scrolls away")
		})
	}
}

// TestHeaderDegradesWithHeight: the header is a box with a gap under it
// from 9 lines up; below that it is two bare lines, then one, and at one
// line the frame is that line alone.
func TestHeaderDegradesWithHeight(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		h     int
		first []string // the frame's first lines, as prefixes
		last  string   // the last line's prefix
	}{
		"9: box and gap": {h: 9, first: []string{"╭───", "│ agentisan", "│ boss ▸", "╰───", "", "╭─ CODERS"}, last: " enter jump"},
		"8: bare":        {h: 8, first: []string{" agentisan", " boss ▸", "╭─ CODERS"}, last: " enter jump"},
		// One line for the groups: it is the selected agent's.
		"4: bare":      {h: 4, first: []string{" agentisan", " boss ▸", "│▸◐ pee01"}, last: " enter jump"},
		"3: one line":  {h: 3, first: []string{" agentisan", "│▸◐ pee01"}, last: " enter jump"},
		"2: no groups": {h: 2, first: []string{" agentisan"}, last: " enter jump"},
		"1: the name":  {h: 1, first: []string{" agentisan"}, last: " agentisan"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ls := lines(dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at}, 80, tc.h, plain))
			require.Len(t, ls, tc.h)
			for i, p := range tc.first {
				if p == "" {
					assert.Empty(t, ls[i])
					continue
				}
				assert.True(t, strings.HasPrefix(ls[i], p), "line %d %q, want %q", i, ls[i], p)
			}
			assert.True(t, strings.HasPrefix(ls[tc.h-1], tc.last), "last line %q", ls[tc.h-1])
		})
	}
}

// TestBtopButton: the button sits at the right edge of the header's first
// line, only when herdr can open btop and the line has room for it, and it
// retains its own style.
func TestBtopButton(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		btop bool
		w, h int
		want string // the line's suffix; "" for no button
	}{
		"boxed":                {btop: true, w: 80, h: 24, want: "  [ btop ] │"},
		"bare":                 {btop: true, w: 80, h: 6, want: "  [ btop ]"},
		"no opener, no button": {btop: false, w: 80, h: 24},
		"too narrow for it":    {btop: true, w: 20, h: 24},
		"just wide enough":     {btop: true, w: 24, h: 24, want: "[ btop ] │"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := dashboard.Frame{Snapshot: fixture(t, "full"), Now: at, Btop: tc.btop, Selection: dashboard.Selection{Agent: 1}}
			out := dashboard.Render(f, tc.w, tc.h, plain)
			if tc.want == "" {
				assert.NotContains(t, out, "btop")
				return
			}
			first := lines(out)[1]
			if tc.h < 9 {
				first = lines(out)[0]
			}
			assert.True(t, strings.HasSuffix(first, tc.want), "%q", first)
			assert.Contains(t, selectedLine(t, dashboard.Render(f, tc.w, tc.h, attrs)), "pee02", "the button is not the selected line")
		})
	}
}

// TestRenderClock: the header shows the frame's clock as HH:MM in the
// clock's own location, at the right of the boss line.
func TestRenderClock(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		now  time.Time
		want string
	}{
		"the zero time":                    {now: time.Time{}, want: "00:00"},
		"midnight":                         {now: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC), want: "00:00"},
		"one minute to midnight":           {now: time.Date(2026, 10, 9, 23, 59, 59, 0, time.UTC), want: "23:59"},
		"a fixed zone keeps its wall time": {now: time.Date(2026, 10, 9, 23, 59, 0, 0, time.FixedZone("UTC-7", -7*3600)), want: "23:59"},
		"a zone east of UTC":               {now: time.Date(2026, 10, 9, 8, 5, 0, 0, time.FixedZone("UTC+13", 13*3600)), want: "08:05"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: tc.now}, 120, 40, plain)
			boss := lineWith(t, out, "boss ▸")
			assert.True(t, strings.HasSuffix(boss, " "+tc.want+" │"), "%q", boss)
		})
	}
}

// TestRenderIgnoresAnInvalidSelection: a selection that names no agent draws
// no highlight and still a whole frame, never a panic.
func TestRenderIgnoresAnInvalidSelection(t *testing.T) {
	t.Parallel()

	tests := map[string]dashboard.Selection{
		"a group past the last":  {Group: 99},
		"an agent past the last": {Agent: 99},
		"a negative group":       {Group: -1},
		"a negative agent":       {Agent: -1},
		"a huge group":           {Group: 1 << 62},
	}
	for name, sel := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Selection: sel, Now: at}, 80, 24, attrs)
			ls := lines(out)
			require.Len(t, ls, 24)
			for _, l := range ls {
				for _, m := range sgr.FindAllStringSubmatch(l, -1) {
					assert.False(t, hasParam(m[1], "7"), "reverse video on %q", ansi.Strip(l))
				}
			}
		})
	}
}

// TestGroupsKeepTheSnapshotOrder: the daemon orders the groups, so the
// dashboard draws them, and walks them, in the order the snapshot gives:
// worker types it has never heard of in the user's order, and v12's groups
// in any order, never re-sorted by a rank of its own.
func TestGroupsKeepTheSnapshotOrder(t *testing.T) {
	t.Parallel()

	snap := func(names ...string) *snapshot.Snapshot {
		s := &snapshot.Snapshot{V: 1, At: at, Team: "t"}
		for _, n := range names {
			s.Groups = append(s.Groups, snapshot.Group{Name: n, Agents: []snapshot.Agent{{Name: n + "-1", PaneID: "w:" + n, Status: snapshot.StatusIdle}}})
		}
		return s
	}
	tests := map[string][]string{
		"the user's worker types":        {"coder", "qa", "precheck", "review", "research", "librarian", "debugger"},
		"v12's groups, reversed":         {"clerk", "research", "codex", "qa", "precheck", "coders"},
		"not alphabetical":               {"zeta", "Beta", "alpha"},
		"a non-ASCII group first":        {"日本語", "coders"},
		"one group":                      {"qa"},
		"v12's groups in v12's order":    {"coders", "precheck", "qa", "codex", "research", "clerk"},
		"a debugger before the coders":   {"debugger", "coders"},
		"case variants keep their place": {"QA", "qa", "Qa"},
	}
	for name, names := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := snap(names...)
			frame := dashboard.Render(dashboard.Frame{Snapshot: s, Now: at}, 120, 60, plain)
			last := -1
			for _, n := range names {
				// Each group's one row, by its agent's name: a title is
				// upper-cased, so case variants share one.
				i := strings.Index(frame, " "+n+"-1 ")
				require.GreaterOrEqual(t, i, 0, "group %q is not drawn:\n%s", n, frame)
				assert.Greater(t, i, last, "group %q is drawn out of the snapshot's order", n)
				last = i
			}
			src := &script{steps: []func() (snapshot.Snapshot, error){serve(s)}}
			m := started(t, config(src, &recorder{}), 120, 60)
			for i, n := range names {
				assert.Equal(t, n+"-1", selected(t, m), "step %d walks the snapshot's order", i)
				m, _ = press(t, m, keyDown, keyDown) // over the next group's title
			}
		})
	}
}

func TestShortModel(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"opus":              "opus",
		"claude-opus-4-1":   "opus",
		"Opus 4.1":          "opus",
		"sonnet":            "son",
		"claude-sonnet-4-5": "son",
		"Sonnet 4.5":        "son",
		"haiku":             "hai",
		"claude-haiku-4-5":  "hai",
		"fable":             "fab",
		"claude-fable-5-1":  "fab",
		"Fable 5.1":         "fab",
		// A model.id from Claude's statusline (A56), its context suffix
		// and all.
		"claude-opus-5-5[1m]":   "opus",
		"claude-sonnet-5-5[1m]": "son",
		// A gpt- model is its word and its version (A58), so the routing
		// rules' Codex models, and the ones a worker started by hand may
		// run, each draw as their own: gpt-6-sol, gpt-6.1-sol and
		// gpt-5.6-sol all drew sol.
		"gpt-6-luna":  "luna6",
		"gpt-6.1-sol": "sol6.1",
		"gpt-6-astra": "astra6",
		"gpt-6-sol":   "sol6",
		"gpt-5.6-sol": "sol5.6",
		"GPT-6-Luna":  "luna6",
		"GPT-6.1-SOL": "sol6.1",
		"gpt-5-mini":  "mini5",
		"gpt-sol":     "sol",
		// One whose name says codex is cdx and its version, wherever the
		// name says it; what follows codex is not drawn, so -max draws as
		// the plain one (A58).
		"gpt-5-codex":       "cdx5",
		"gpt-5.5-codex":     "cdx5.5",
		"gpt-5.1-codex-max": "cdx5.1",
		"gpt-5 codex":       "cdx5",
		"gpt-codex":         "cdx",
		// One that does not end in a word is gpt and its version: gpt-5.5
		// drew gpt- (R22).
		"gpt-5.5": "gpt5.5",
		"gpt-4o":  "gpt4o",
		"gpt-6-1": "gpt6-1",
		"gpt-":    "gpt",
		// Too wide for the column: the word gives way first, to one cell,
		// then the version.
		"gpt-4.1-mini":  "min4.1",
		"gpt-6.1-luna":  "lun6.1",
		"gpt-6-luna2":   "g6-lun",
		"gpt-123456789": "g12345",
		"gpt-6-日本":      "日本6",
		"gpt-6.1-日本語":   "日6.1",
		// A wide character does not fit one cell, so beside a five-cell
		// version a word that starts with one goes whole.
		"gpt-10.25-日本":       "10.25",
		"gpt-6.1-sol\x1b[2J": "sol6.1",
		// A version as wide as the column keeps five cells of it, after a
		// one-cell word; a name that nests gpt- is still cut to six.
		"gpt-12345":   "g12345",
		"gpt-123456":  "g12345",
		"gpt-gpt-5.5": "ggpt-5",
		// Bytes no agent reports, which a fixture can still hold: invalid,
		// truncated, a lone surrogate or Latin-1 draw as one U+FFFD, and a
		// NUL, CR or LF as a space, which ends the name.
		"gpt-6.1-\xff":       "g6.1-\ufffd",
		"gpt-6-\xe6\x97":     "gpt6-\ufffd",
		"gpt-6-\xed\xa0\x80": "gpt6-\ufffd",
		"gpt-6-\xe9":         "gpt6-\ufffd",
		"gpt-6.1-sol\x00x":   "sol6.1",
		"gpt-6.1-sol\r\n":    "sol6.1",
		// A name is drawn from its bytes as given: an accent precomposed is a
		// letter, one decomposed is a letter and a mark, so no word; and a
		// leading BOM, which report.ValidModel refuses, makes no gpt- name.
		"gpt-6-\u00e9":      "\u00e96",
		"gpt-6-e\u0301":     "gpt6-e\u0301",
		"\ufeffgpt-6.1-sol": "\ufeffgpt-",
		"   ":               "",
		// Any other model whose name says codex is cdx.
		"codex-mini-latest": "cdx",
		"Codex":             "cdx",
		// Any other model is its first word, cut to four cells: a word that
		// is not a gpt- name's.
		"gpt6-luna":        "gpt6",
		"chatgpt-6-luna":   "chat",
		"o3":               "o3",
		"  Gemini 2.5 Pro": "gemi",
		"ÉCLAIR":           "écla",
		// Four cells, not four runes: a wide model never overflows its column.
		"日本モデル": "日本",
		"👍👍👍":   "👍👍",
		"":      "",
	}
	for in, want := range tests {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			got := dashboard.ShortModel(in)
			assert.Equal(t, want, got)
			assert.LessOrEqual(t, ansi.StringWidth(got), dashboard.ModelCells, "the label fits its column")
		})
	}
}

// TestShortModelKeepsTheVersion: whatever a gpt- model's word, the version
// survives whole in its label, so two versions of one word never draw
// alike, and the label fits its column.
func TestShortModelKeepsTheVersion(t *testing.T) {
	t.Parallel()

	versions := []string{"5", "6", "5.5", "5.6", "6.1", "10.2", "6-1"}
	for _, word := range []string{"sol", "luna", "astra", "mini", "codex", "日本"} {
		seen := map[string]string{}
		for _, v := range versions {
			model := "gpt-" + v + "-" + word
			got := dashboard.ShortModel(model)
			assert.LessOrEqual(t, ansi.StringWidth(got), dashboard.ModelCells, model)
			assert.True(t, strings.HasSuffix(got, v), "%s draws %q, which cuts its version", model, got)
			assert.Greater(t, ansi.StringWidth(got), ansi.StringWidth(v), "%s draws %q, with no word", model, got)
			if prev, ok := seen[got]; ok {
				t.Errorf("%s and %s both draw %q", prev, model, got)
			}
			seen[got] = model
		}
	}
}

// TestShortModelTellsTheBindingsApart: every model the routing rules bind,
// and the models a Codex worker started by hand may run beside them, draws
// a label of its own that fits the column, read from the rules file the
// binary embeds, so a binding added later is held to it too.
func TestShortModelTellsTheBindingsApart(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "routing", "rules", "jev-routing-v1.json"))
	require.NoError(t, err)
	var rules struct {
		Bindings map[string]struct {
			ModelID string `json:"model_id"`
		} `json:"bindings"`
	}
	require.NoError(t, json.Unmarshal(raw, &rules))
	require.NotEmpty(t, rules.Bindings)

	models := []string{"gpt-5.5", "gpt-6-sol", "gpt-5.6-sol"}
	for _, name := range slices.Sorted(maps.Keys(rules.Bindings)) {
		models = append(models, rules.Bindings[name].ModelID)
	}
	seen := map[string]string{}
	for _, m := range models {
		got := dashboard.ShortModel(m)
		require.NotEmpty(t, got, m)
		assert.LessOrEqual(t, ansi.StringWidth(got), dashboard.ModelCells, m)
		if prev, ok := seen[got]; ok {
			t.Errorf("%s and %s both draw %q", prev, m, got)
		}
		seen[got] = m
	}
}

// TestTheModelColumnWidensIntoTheStage: on the user's portrait pane, 97
// cells wide, on a narrow 80 and wider, a team running gpt- models keeps
// every column: the model column's two extra cells come out of the stage,
// which takes what is left, and every other column keeps its width.
func TestTheModelColumnWidensIntoTheStage(t *testing.T) {
	t.Parallel()

	gpt := fixture(t, "codex").Groups
	four := slices.Clone(gpt)
	for i := range four {
		four[i].Agents = slices.Clone(four[i].Agents)
		for j := range four[i].Agents {
			four[i].Agents[j].Model = "claude-opus-5-5"
		}
	}
	const state, model, item, stage, clock = 0, 1, 2, 3, 4
	for _, w := range []int{80, 97, 120} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			t.Parallel()
			name, cols := dashboard.ColumnWidths(gpt, at, w)
			name4, cols4 := dashboard.ColumnWidths(four, at, w)
			require.Equal(t, dashboard.ModelCells, cols[model], "the column is as wide as sol6.1")
			require.Equal(t, 4, cols4[model], "and opus is four cells")
			for _, c := range []int{state, item, stage, clock} {
				assert.Positive(t, cols[c], "column %d drops", c)
			}
			assert.Equal(t, name4, name, "the name keeps its width")
			assert.Equal(t, cols4[stage]-2, cols[stage], "the stage gives up the two cells")
			for _, c := range []int{state, item, clock} {
				assert.Equal(t, cols4[c], cols[c], "column %d keeps its width", c)
			}
		})
	}
}

// TestTheModelColumnAtTheCaps: with every name and item past its cap, the
// user's 97-cell pane and a 120 still keep every column beside a six-cell
// model, the stage giving up the two cells (A58). At 80 this team's row has
// no two cells to spare, so the time column, the first the renderer drops,
// gives way, where the same team on four-cell models keeps it.
func TestTheModelColumnAtTheCaps(t *testing.T) {
	t.Parallel()

	capped := func(model string) []snapshot.Group {
		groups := fixture(t, "codex").Groups
		for i := range groups {
			for j := range groups[i].Agents {
				a := &groups[i].Agents[j]
				a.Name, a.Item = strings.Repeat("n", 20), strings.Repeat("i", 20)
				if model != "" {
					a.Model = model
				}
			}
		}
		return groups
	}
	gpt, four := capped(""), capped("claude-opus-5-5")
	const state, model, item, stage, clock = 0, 1, 2, 3, 4
	for _, w := range []int{97, 120} {
		name, cols := dashboard.ColumnWidths(gpt, at, w)
		name4, cols4 := dashboard.ColumnWidths(four, at, w)
		require.Equal(t, dashboard.ModelCells, cols[model], "at %d the column is as wide as sol6.1", w)
		for _, c := range []int{state, item, stage, clock} {
			assert.Positive(t, cols[c], "at %d column %d drops", w, c)
		}
		assert.Equal(t, name4, name, "at %d the name keeps its width", w)
		assert.Equal(t, cols4[stage]-2, cols[stage], "at %d the stage gives up the two cells", w)
	}
	_, cols := dashboard.ColumnWidths(gpt, at, 80)
	_, cols4 := dashboard.ColumnWidths(four, at, 80)
	assert.Positive(t, cols4[clock], "four-cell models keep the time at 80")
	assert.Zero(t, cols[clock], "a six-cell model's row drops the time at 80")
	for _, c := range []int{state, model, item, stage} {
		assert.Positive(t, cols[c], "at 80 column %d drops", c)
	}
}

// truecolor is the SGR fragment lipgloss writes for a 24-bit foreground.
func truecolor(hex string) string {
	var r, g, b int
	_, _ = fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
	return fmt.Sprintf("38;2;%d;%d;%d", r, g, b)
}

// TestCtxColour: ctx is coloured by the rotation thresholds (ADR-001 D7),
// in the agent's row and on the boss line, under a TrueColor profile.
func TestCtxColour(t *testing.T) {
	t.Parallel()

	var (
		green  = paletteHex(dashboard.PaletteGreen)
		yellow = paletteHex(dashboard.PaletteYellow)
		orange = paletteHex(dashboard.PaletteOrange)
		red    = paletteHex(dashboard.PaletteRed)
	)
	tests := map[string]struct {
		ctx  int
		th   dashboard.Thresholds
		want string
	}{
		"0 is green":                   {ctx: 0, want: green},
		"54 is green":                  {ctx: 54, want: green},
		"55, soft, is yellow":          {ctx: 55, want: yellow},
		"64 is yellow":                 {ctx: 64, want: yellow},
		"65, hard, is orange":          {ctx: 65, want: orange},
		"74 is orange":                 {ctx: 74, want: orange},
		"75, ceiling, is red":          {ctx: 75, want: red},
		"80 is red":                    {ctx: 80, want: red},
		"100 is red":                   {ctx: 100, want: red},
		"custom thresholds: 30 warns":  {ctx: 30, th: dashboard.Thresholds{Soft: 20, Hard: 40, Ceiling: 60}, want: yellow},
		"custom thresholds: 60 is red": {ctx: 60, th: dashboard.Thresholds{Soft: 20, Hard: 40, Ceiling: 60}, want: red},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := snapshot.Agent{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusWorking, Model: "opus", Ctx: new(tc.ctx)}
			boss := snapshot.Boss{Agent: a}
			boss.Name = "boss"
			snap := &snapshot.Snapshot{V: 1, Team: "t", Boss: &boss, Groups: []snapshot.Group{{Name: "coders", Agents: []snapshot.Agent{a}}}}
			opts := dashboard.Options{Profile: colorprofile.TrueColor, Thresholds: tc.th}

			// Select nothing so the cue is measured without selection styling.
			out := dashboard.Render(dashboard.Frame{Snapshot: snap, Selection: dashboard.Selection{Group: -1}, Now: at}, 80, 24, opts)
			pct := regexp.MustCompile(regexp.QuoteMeta(truecolor(tc.want)) + `[0-9;]*m\s*` + fmt.Sprint(tc.ctx) + `%`)
			assert.Len(t, pct.FindAllString(out, -1), 2, "the row and the boss line each colour %d%% %s", tc.ctx, tc.want)
		})
	}
}

// TestRenderStatusIcons: each status has its own icon in the agent's row.
func TestRenderStatusIcons(t *testing.T) {
	t.Parallel()

	tests := map[snapshot.Status]string{
		// ADR-001's frozen $team token: ◐ is working, ● is idle.
		snapshot.StatusWorking: "◐",
		snapshot.StatusIdle:    "●",
		snapshot.StatusBlocked: "⚠",
		snapshot.StatusDone:    "✔",
		snapshot.StatusReady:   "⟳",
		snapshot.StatusUnknown: "?",
	}
	for status, icon := range tests {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			snap := &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{
				{Name: "g", Agents: []snapshot.Agent{{Name: "a1", Status: status, Model: "opus", Ctx: new(1)}}},
			}}
			out := dashboard.Render(dashboard.Frame{Snapshot: snap, Selection: dashboard.Selection{Group: -1}, Now: at}, 80, 24, plain)
			assert.Contains(t, out, "│ "+icon+" a1 ")
			assert.Contains(t, out, "╭─ G · 1 "+icon+"1 ─", "the title counts it with the same glyph")
		})
	}
}

// TestRenderStatusColours: under TrueColor each status icon carries its
// colour.
func TestRenderStatusColours(t *testing.T) {
	t.Parallel()

	tests := map[snapshot.Status]string{
		snapshot.StatusWorking: paletteHex(dashboard.PaletteGreen),
		snapshot.StatusIdle:    paletteHex(dashboard.PaletteYellow),
		snapshot.StatusBlocked: paletteHex(dashboard.PaletteRed),
		snapshot.StatusDone:    paletteHex(dashboard.PaletteSecondary),
		snapshot.StatusReady:   paletteHex(dashboard.PaletteCyan),
	}
	for status, hex := range tests {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			snap := &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{
				{Name: "g", Agents: []snapshot.Agent{{Name: "a1", Status: status, Model: "opus"}, {Name: "a2", Status: status}}},
			}}
			// Select the second agent: selection styling on the first would
			// change its SGR.
			f := dashboard.Frame{Snapshot: snap, Selection: dashboard.Selection{Agent: 1}, Now: at}
			out := dashboard.Render(f, 80, 24, dashboard.Options{Profile: colorprofile.TrueColor})
			icon := regexp.MustCompile(regexp.QuoteMeta(truecolor(hex)) + `[0-9;]*m` + regexp.QuoteMeta(dashboard.StatusIcon(status)))
			assert.Regexp(t, icon, out)
		})
	}
}

// TestRenderProjectColour: the project's name is drawn in its colour, and
// the header box's border with it.
func TestRenderProjectColour(t *testing.T) {
	t.Parallel()

	out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at}, 120, 40, dashboard.Options{Profile: colorprofile.TrueColor})
	assert.Regexp(t, regexp.QuoteMeta(truecolor("#bd93f9"))+`[0-9;]*magentisan`, out)
	assert.Regexp(t, `^\x1b\[[0-9;]*`+regexp.QuoteMeta(truecolor("#bd93f9"))+`[0-9;]*m╭`, out)
}

// TestRenderSlotsColour: the slots are drawn as a note when no slot is free,
// and a held slot is not free (A40).
func TestRenderSlotsColour(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		slots snapshot.Slots
		text  string
		note  bool
	}{
		"one free":               {slots: snapshot.Slots{Used: 1, Total: 2}, text: "slots 1/2"},
		"all used":               {slots: snapshot.Slots{Used: 2, Total: 2}, text: "slots 2/2", note: true},
		"one free beside a hold": {slots: snapshot.Slots{Used: 1, Total: 3, Held: 1}, text: "slots 1/2 (1 held)"},
		"the rest used":          {slots: snapshot.Slots{Used: 2, Total: 3, Held: 1}, text: "slots 2/2 (1 held)", note: true},
		"all held":               {slots: snapshot.Slots{Total: 2, Held: 2}, text: "slots 0/0 (2 held)", note: true},
		"none at all":            {slots: snapshot.Slots{}, text: "slots 0/0"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			snap := &snapshot.Snapshot{V: 1, Team: "t", Project: &snapshot.Project{Slots: &tc.slots}}
			out := dashboard.Render(dashboard.Frame{Snapshot: snap, Now: at}, 80, 24, dashboard.Options{Profile: colorprofile.TrueColor})
			require.Contains(t, ansi.Strip(out), tc.text)
			note := regexp.MustCompile(regexp.QuoteMeta(truecolor(paletteHex(dashboard.PaletteYellow))) + `[0-9;]*m` + regexp.QuoteMeta(tc.text))
			assert.Equal(t, tc.note, note.MatchString(out), "drawn as a note")
		})
	}
}

// TestRenderSelectionPointer: the selected agent's row, and only that
// row, carries the monochrome selection pointer.
func TestRenderSelectionPointer(t *testing.T) {
	t.Parallel()

	f := dashboard.Frame{Snapshot: fixture(t, "full"), Selection: dashboard.Selection{Agent: 1}, Now: at}
	line := selectedLine(t, dashboard.Render(f, 120, 40, attrs))
	assert.Contains(t, line, "◐ pee02")
	assert.Contains(t, line, "J1 re-queued", "the whole row, stage included")
	assert.NotContains(t, line, "pee03")
}

func TestRenderFooter(t *testing.T) {
	t.Parallel()

	const hints = "enter jump · ↑↓ move · b board · ? help · q quit"
	// one is a board with an agent to jump to.
	one := &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{{Name: "a", Status: snapshot.StatusIdle}}}}}
	tests := map[string]struct {
		frame dashboard.Frame
		want  string
	}{
		"hints alone": {frame: dashboard.Frame{Snapshot: one, Now: at}, want: " " + hints},
		// m opens btop from the dashboard. The shortcut is only
		// advertised where herdr is reachable.
		"the btop hint with herdr": {frame: dashboard.Frame{Snapshot: one, Now: at, Btop: true}, want: " enter jump · ↑↓ move · b board · m btop · ? help · q quit"},
		"a note leads the hints": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Note: "focus off"},
			want:  " focus off · " + hints,
		},
		"errors lead the note": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Note: "focus off", Errors: []error{errors.New("e1"), nil, errors.New("e2")}},
			want:  " ✖ e1 · ✖ e2 · focus off · " + hints,
		},
		"a long error is cut to one line": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Errors: []error{errors.New(strings.Repeat("x", 200))}},
			want:  " ✖ " + strings.Repeat("x", 75) + "…",
		},
		"an error's newlines stay on one line": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Errors: []error{errors.New("a\nb")}},
			want:  " ✖ a b · " + hints,
		},
		// A workspace id from herdr or HERDR_WORKSPACE_ID reaches the footer
		// as it came: its escapes cannot drive the terminal.
		"escapes in an error and a note are drawn inert": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Note: "(w\x1b]0;x\x07)", Errors: []error{errors.New("(w\x1b[2J9)")}},
			want:  " ✖ (w [2J9) · (w ]0;x ) · " + hints,
		},
		// Enter and the arrows act on an agent: with none on the screen they
		// do nothing, and are not offered, so help and quit fit.
		"no board yet":   {frame: dashboard.Frame{Now: at}, want: " b board · ? help · q quit"},
		"no board, btop": {frame: dashboard.Frame{Now: at, Btop: true}, want: " b board · m btop · ? help · q quit"},
		"no team here": {
			frame: dashboard.Frame{Now: at, NoTeam: dashboard.ErrNotATeamsWorkspace, Errors: []error{errors.New("this workspace (w9) is not a team's; pass --project")}},
			want:  " ✖ this workspace (w9) is not a team's; pass --project · b board · ? help · q …",
		},
		"a team with no agents": {
			frame: dashboard.Frame{Snapshot: &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{{Name: "g"}}}, Now: at},
			want:  " b board · ? help · q quit",
		},
		"a query that matches no agent": {
			frame: dashboard.Frame{Snapshot: &snapshot.Snapshot{V: 1, Team: "t"}, Now: at, Search: true, Query: "zz"},
			want:  " /zz▏ · esc clear",
		},
		"a query that matches one": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Search: true, Query: "a"},
			want:  " /a▏ · enter jump · ↑↓ move · esc clear",
		},
		"a group's view with no agents": {
			frame: dashboard.Frame{Snapshot: &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{{Name: "g"}}}, Now: at, Group: "g"},
			want:  " b board · esc back · ? help · q quit",
		},
		"a group's view with one": {
			frame: dashboard.Frame{Snapshot: one, Now: at, Group: "g"},
			want:  " enter jump · ↑↓ move · b board · esc back · ? help · q quit",
		},
		"the agents out of view, on the right": {
			frame: dashboard.Frame{Snapshot: &snapshot.Snapshot{V: 1, Team: "t", Groups: []snapshot.Group{{Name: "g", Agents: slices.Repeat([]snapshot.Agent{{Name: "a", Status: snapshot.StatusIdle}}, 40)}}}, Now: at},
			want:  " " + hints + strings.Repeat(" ", 80-1-len([]rune(hints))-1-4) + " ↓24",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ls := lines(dashboard.Render(tc.frame, 80, 24, plain))
			assert.Equal(t, tc.want, ls[len(ls)-1])
		})
	}
}

// TestHelpOverlay: the help names every key that works and every status
// glyph, and mentions btop only where it can be opened.
func TestHelpOverlay(t *testing.T) {
	t.Parallel()

	for _, btop := range []bool{false, true} {
		t.Run(fmt.Sprint("btop=", btop), func(t *testing.T) {
			t.Parallel()
			out := dashboard.Render(dashboard.Frame{Snapshot: fixture(t, "full"), Now: at, Help: true, Btop: btop}, 120, 40, plain)
			for _, s := range []string{"╭ help", "↑ ↓", "enter", "click", "?", "q", "◐ working", "● idle", "⚠ blocked", "✔ done", "⟳ ready", "? unknown", "▸ shell"} {
				assert.Contains(t, out, s)
			}
			assert.Regexp(t, `/ +search`, out)
			assert.Equal(t, btop, strings.Contains(out, "m / click"))
			for _, s := range []string{"← →", "b back"} {
				assert.NotContains(t, out, s, "keys that do nothing are not advertised")
			}
		})
	}
}

// cell is one terminal cell of a drawn line: the cluster that starts in it,
// "" for the second cell of a wide one, then any zero-width cluster drawn
// after the cell, and the SGR in force there.
type cell struct{ text, sgr string }

// sgrAt matches an SGR sequence at the start of a string.
var sgrAt = regexp.MustCompile(`^\x1b\[([0-9;:]*)m`)

// cellsOf is l's cells, padded with blank ones to w: a frame drops its
// lines' trailing spaces, which are blank cells all the same.
func cellsOf(l string, w int) []cell {
	var out []cell
	cur, pending := "", ""
	for l != "" {
		if m := sgrAt.FindStringSubmatch(l); m != nil {
			cur = m[0]
			if m[1] == "" || m[1] == "0" {
				cur = ""
			}
			l = l[len(m[0]):]
			continue
		}
		c, cw := ansi.FirstGraphemeCluster(l, ansi.GraphemeWidth)
		l = l[len(c):]
		if cw == 0 {
			if len(out) == 0 {
				pending += c
			} else {
				out[len(out)-1].text += c
			}
			continue
		}
		out = append(out, cell{pending + c, cur})
		pending = ""
		for range cw - 1 {
			out = append(out, cell{"", cur})
		}
	}
	for len(out) < w {
		out = append(out, cell{" ", ""})
	}
	return out
}

// TestHelpOverWideCharacters: the help box covers its own cells and no
// others. A wide character the box cuts at either edge leaves a space in its
// cell outside the box, in its own style, so the rest of the line, a
// selected row's styling included, stays as it was, in the overview
// and in a group's view. A zero-width character goes with the cell before
// it, so one the box covers is not drawn beside it, and one beside the box
// is, also where it starts the item's segment: every item starts with one,
// and in a group's view the box's left edge falls where an item starts. An
// emoji is cut by its cluster's width, as the rest of the renderer measures
// it: a VS16 emoji, U+2764 U+FE0F, is two cells though its runes add up to
// one, and a ZWJ emoji, three wide characters joined by U+200D, is two
// though its runes add up to six.
func TestHelpOverWideCharacters(t *testing.T) {
	t.Parallel()

	var agents []snapshot.Agent
	for i, name := range []string{"漢字漢字漢字漢字", "a漢字漢字漢字漢字", "ab漢字漢字漢字漢字"} {
		agents = append(agents, snapshot.Agent{
			Name: name, PaneID: fmt.Sprintf("w1:p%d", i), Status: snapshot.StatusWorking,
			Item: "\u200b" + strings.Repeat("❤\ufe0f\u200b👨\u200d👩\u200d👧項目\u200b", 20), Stage: strings.Repeat("レ\u200bビュー中です", 10),
		})
	}
	snap := &snapshot.Snapshot{V: 1, At: at, Team: "t", Groups: []snapshot.Group{{Name: "g", Agents: agents}}}
	for view, h := range map[string]int{"": 8, "g": 24} {
		t.Run("view "+view, func(t *testing.T) {
			t.Parallel()
			edges := map[string]int{}
			// emoji counts a cluster the box cuts by the emoji it is.
			emoji := func(c cell) {
				if strings.Contains(c.text, "\ufe0f") {
					edges["vs16"]++
				}
				if strings.Contains(c.text, "\u200d") {
					edges["zwj"]++
				}
			}
			for w := 50; w < 66; w++ {
				for a := range agents {
					f := dashboard.Frame{Snapshot: snap, Now: at, Selection: dashboard.Selection{Agent: a}, Group: view}
					base := lines(dashboard.Render(f, w, h, fullColour))
					f.Help = true
					help := lines(dashboard.Render(f, w, h, fullColour))
					top := slices.IndexFunc(help, func(l string) bool { return strings.Contains(ansi.Strip(l), "╭ help") })
					require.GreaterOrEqual(t, top, 0)
					// The box is [x0, x1): its title is "╭ help ─…─╮", and a
					// group's view draws boxes of its own around it.
					first := cellsOf(help[top], w)
					x0 := strings.Index(ansi.Strip(help[top]), "╭ help")
					require.GreaterOrEqual(t, x0, 0)
					x0 = ansi.StringWidth(ansi.Strip(help[top])[:x0])
					x1 := x0 + slices.IndexFunc(first[x0:], func(c cell) bool { return c.text == "╮" }) + 1
					require.Positive(t, x0)
					require.Greater(t, x1, x0)
					require.LessOrEqual(t, x1, w)
					for y := top; y < h; y++ {
						got, want := cellsOf(help[y], w), cellsOf(base[y], w)
						if y > top && got[x0].text != "│" && got[x0].text != "╰" {
							break // under the box
						}
						// A wide character's second cell is blank, but for the
						// zero-width ones drawn after it.
						if ansi.StringWidth(want[x0].text) == 0 {
							emoji(want[x0-1])
							want[x0-1].text = " "
							edges["left"]++
						}
						if x1 < w && ansi.StringWidth(want[x1].text) == 0 {
							emoji(want[x1-1])
							want[x1].text = " " + want[x1].text
							edges["right"]++
						}
						if strings.Contains(want[x1-1].text, "\u200b") {
							edges["zero-width"]++
						}
						label := fmt.Sprintf("%dx%d, agent %d, line %d", w, h, a, y)
						require.Equal(t, want[:x0], got[:x0], "left of the box: %s", label)
						require.Equal(t, want[x1:], got[x1:], "right of the box: %s", label)
						require.Contains(t, []string{"╮", "│", "╯"}, got[x1-1].text, "the box's right edge is its own: %s", label)
					}
				}
			}
			assert.Positive(t, edges["left"], "the sweep cuts a wide character at the box's left edge")
			assert.Positive(t, edges["right"], "the sweep cuts a wide character at the box's right edge")
			assert.Positive(t, edges["zero-width"], "the sweep covers a zero-width character with the box's right edge")
			assert.Positive(t, edges["vs16"], "the sweep cuts a VS16 emoji at an edge of the box")
			assert.Positive(t, edges["zwj"], "the sweep cuts a ZWJ emoji at an edge of the box")
		})
	}
}

// TestPlaceKeepsAZeroWidthClusterWithItsCell: place draws a box over a
// line and keeps a zero-width cluster with the cell before it, and one at
// the line's start with the first cell, wherever the line's segments break:
// one with a cell the box covers is not drawn, and one with a cell beside
// the box is, once. The box is "XY", over [x, x+2), or empty.
func TestPlaceKeepsAZeroWidthClusterWithItsCell(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		base []string
		x    int
		want string
	}{
		"inside a segment, after the cell left of the box":     {[]string{"ab\u200bcd"}, 2, "ab\u200bXY"},
		"starting the segment at the box's left edge":          {[]string{"ab", "\u200bcd"}, 2, "ab\u200bXY"},
		"a segment of its own at the box's left edge":          {[]string{"ab", "\u200b", "cd"}, 2, "ab\u200bXY"},
		"after an empty segment at the box's left edge":        {[]string{"ab", "", "\u200bcd"}, 2, "ab\u200bXY"},
		"ending the segment at the box's left edge":            {[]string{"ab\u200b", "cd"}, 2, "ab\u200bXY"},
		"inside a segment, after the box's last cell":          {[]string{"abcd\u0301ef"}, 2, "abXYef"},
		"starting the segment at the box's right edge":         {[]string{"abcd", "\u0301ef"}, 2, "abXYef"},
		"a segment of its own at the box's right edge":         {[]string{"abcd", "\u0301", "ef"}, 2, "abXYef"},
		"ending the segment at the box's right edge":           {[]string{"abcd\u0301", "ef"}, 2, "abXYef"},
		"after the cell right of the box, starting its own":    {[]string{"abcde", "\u0301f"}, 2, "abXYe\u0301f"},
		"at the line's start, the box there":                   {[]string{"\u200b", "ab"}, 0, "XY"},
		"at the line's start, the box past it":                 {[]string{"\u200b", "abcd"}, 1, "\u200baXYd"},
		"at the line's start, in its segment, the box past it": {[]string{"\u200babcd"}, 1, "\u200baXYd"},
		"a wide character cut at each edge":                    {[]string{"a漢", "字b"}, 2, "a XY b"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, dashboard.PlaceText(tc.base, tc.x, "XY"))
		})
	}
	t.Run("an empty box at the line's start", func(t *testing.T) {
		t.Parallel()
		for _, base := range [][]string{{"\u200bab"}, {"\u200b", "ab"}} {
			assert.Equal(t, "\u200bab", dashboard.PlaceText(base, 0, ""), "%q: drawn once, by the cut that takes the first cell", base)
		}
	})
}

// TestPlaceCutsAsTheUnsplitText: where a line's segments break changes
// nothing place draws. Every split of a text at its grapheme clusters' edges
// draws, with the box at every column, what the text as one segment draws:
// its zero-width clusters (a ZWSP, a lone combining mark and a BOM) at
// either edge of the box, and its VS16 and ZWJ emoji cut by it. An empty box
// at a cluster's edge draws the text unchanged: every zero-width cluster
// once.
func TestPlaceCutsAsTheUnsplitText(t *testing.T) {
	t.Parallel()

	const text = "a\u200b\u0301漢\u200b❤\ufe0fb👨\u200d👩\u200d👧\ufeffc"
	var clusters []string
	zeroWidth := 0
	for rest := text; rest != ""; {
		c, w := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		clusters = append(clusters, c)
		if w == 0 {
			zeroWidth++
		}
		rest = rest[len(c):]
	}
	require.Len(t, clusters, 10, "%q", clusters)
	require.Equal(t, 4, zeroWidth, "%q", clusters)
	edges := map[int]bool{}
	for col, i := 0, 0; i <= len(clusters); i++ {
		edges[col] = true
		if i < len(clusters) {
			col += ansi.StringWidth(clusters[i])
		}
	}
	for split := range 1 << (len(clusters) - 1) {
		segs := []string{clusters[0]}
		for i, c := range clusters[1:] {
			if split&(1<<i) != 0 {
				segs = append(segs, c)
			} else {
				segs[len(segs)-1] += c
			}
		}
		for x := range ansi.StringWidth(text) + 1 {
			require.Equal(t, dashboard.PlaceText([]string{text}, x, "XY"), dashboard.PlaceText(segs, x, "XY"), "%q, the box at %d", segs, x)
			if edges[x] {
				require.Equal(t, text, dashboard.PlaceText(segs, x, ""), "%q, an empty box at %d", segs, x)
			}
		}
	}
}

// TestCutKeepsNothingItCutsAway: a segment cut down to nothing is not kept,
// so a frame drops the spaces that end its line, as it does where no
// reverse-video segment follows them: an empty one, or one that starts
// where the frame ends.
func TestCutKeepsNothingItCutsAway(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "ab", dashboard.ClipText([]string{"ab  ", ""}, []bool{false, true}, 10), "an empty reverse segment")
	assert.Equal(t, "ab", dashboard.ClipText([]string{"ab  ", "cd"}, []bool{false, true}, 4), "a reverse segment past the frame")
}

// TestSampleSnapshotMirrorsTheFixture: docs/dashboard/sample-snapshot.json is
// what a reader copies to try the dashboard. It must stay the snapshot the
// goldens were drawn from.
func TestSampleSnapshotMirrorsTheFixture(t *testing.T) {
	t.Parallel()

	sample, err := snapshot.FileSource{Path: filepath.Join("..", "..", "docs", "dashboard", "sample-snapshot.json")}.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, *fixture(t, "full"), sample)
}

// TestATitleSelectionOutOfRangeDrawsNone (#279): a Frame whose Selection
// names a title by a group index the snapshot does not have (negative,
// one past the end, the largest int) draws no pointer, and the footer says
// Enter jumps, as with no title at all.
func TestATitleSelectionOutOfRangeDrawsNone(t *testing.T) {
	t.Parallel()

	snap := fixture(t, "full")
	for _, g := range []int{-1, len(snap.Groups), math.MaxInt} {
		f := dashboard.Frame{Snapshot: snap, Now: at, Selection: dashboard.Selection{Group: g, Title: true}}
		out := ansi.Strip(dashboard.Render(f, 120, 40, attrs))
		assert.NotContains(t, out, "╭▸", "group %d", g)
		assert.NotContains(t, out, "│▸", "group %d", g)
		assert.Contains(t, out, " enter jump · ↑↓ move", "group %d", g)
	}
}

// TestHelpSaysWhatEnterDoes (#279): the help's Enter row names all three
// things Enter does: jump to an agent, open a group from its title, and
// expand or collapse a board post.
func TestHelpSaysWhatEnterDoes(t *testing.T) {
	t.Parallel()

	f := dashboard.Frame{Snapshot: fixture(t, "full"), Now: at, Help: true, Btop: true}
	row := lineWith(t, ansi.Strip(dashboard.Render(f, 80, 24, plain)), "enter  ")
	assert.Contains(t, row, "jump, open group/toggle post")
}
