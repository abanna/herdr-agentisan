package dashboard_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// digestNow is the instant every digest is rendered at.
var digestNow = time.Date(2026, 12, 14, 22, 6, 0, 0, time.UTC)

func TestReadInDigest(t *testing.T) {
	t.Parallel()
	s := snapshot.Snapshot{Team: "app", At: digestNow}
	check := func(rows string) {
		t.Helper()
		got := dashboard.ReadInDigest(s, digestNow)
		want := dashboard.Digest(s, digestNow) + "PRs cached, possibly incomplete. Snapshot time does not date checks.\n" + rows
		assert.Equal(t, want, got)
	}
	check("")
	boss := digestSeat("a-boss")
	boss.Model = "opus"
	s.Boss = &snapshot.Boss{Agent: boss}
	const first = "a-boss pane=w1:p1 model=opus\n"
	check(first)
	a, b := digestSeat("a-coder"), digestSeat("a-qa")
	a.PaneID, a.Model = "w1:p2", strings.Repeat("x", 160)
	b.PaneID = ""
	s.Groups = []snapshot.Group{{Name: "coder", Agents: []snapshot.Agent{a}}, {Name: "qa", Agents: []snapshot.Agent{b}}}
	check(first + "a-coder pane=w1:p2 model=" + a.Model + "\na-qa pane=unknown model=unknown\n")
	s.Boss = nil
	s.Groups[0].Agents[0] = snapshot.Agent{Name: "a\nb", PaneID: "p\r", Model: "\x1bx"}
	check("a b pane=p  model= x\na-qa pane=unknown model=unknown\n")
}

// digestSeat is an agent row with every field the digest shows set, at rest
// for 90 s; each case changes what it tests.
func digestSeat(name string) snapshot.Agent {
	return snapshot.Agent{
		Name: name, PaneID: "w1:p1", Status: snapshot.StatusIdle, Kind: "claude", Ctx: new(43),
		Item: "#267", Stage: "planning", IdleSince: new(digestNow.Add(-90 * time.Second)),
	}
}

// TestDigestSeat: each of a seat's columns, as the snapshot reports it or
// does not, its idle time as Elapsed tells it, and a line past the width
// cut with "…".
func TestDigestSeat(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		edit func(*snapshot.Agent)
		want string
	}{
		"every field":                 {edit: func(_ *snapshot.Agent) {}, want: "  ha-coder-1      claude  43%  idle         1m  #267     planning"},
		"no ctx":                      {edit: func(a *snapshot.Agent) { a.Ctx = nil }, want: "  ha-coder-1      claude    –  idle         1m  #267     planning"},
		"at work, never at rest":      {edit: func(a *snapshot.Agent) { a.IdleSince = nil }, want: "  ha-coder-1      claude  43%  idle          –  #267     planning"},
		"at rest under a minute":      {edit: func(a *snapshot.Agent) { a.IdleSince = new(digestNow.Add(-45 * time.Second)) }, want: "  ha-coder-1      claude  43%  idle         0m  #267     planning"},
		"at rest for hours":           {edit: func(a *snapshot.Agent) { a.IdleSince = new(digestNow.Add(-(110*time.Minute + 30*time.Second))) }, want: "  ha-coder-1      claude  43%  idle      1h50m  #267     planning"},
		"at rest for days":            {edit: func(a *snapshot.Agent) { a.IdleSince = new(digestNow.Add(-(56 * time.Hour))) }, want: "  ha-coder-1      claude  43%  idle      2d08h  #267     planning"},
		"at rest since after now":     {edit: func(a *snapshot.Agent) { a.IdleSince = new(digestNow.Add(time.Minute)) }, want: "  ha-coder-1      claude  43%  idle          –  #267     planning"},
		"a shell":                     {edit: func(a *snapshot.Agent) { a.Kind, a.Shell = "", true }, want: "  ha-coder-1      shell   43%  idle         1m  #267     planning"},
		"no agent detected":           {edit: func(a *snapshot.Agent) { a.Kind = "" }, want: "  ha-coder-1      –       43%  idle         1m  #267     planning"},
		"no item or stage":            {edit: func(a *snapshot.Agent) { a.Item, a.Stage = "", "" }, want: "  ha-coder-1      claude  43%  idle         1m  –        –"},
		"an old stage":                {edit: func(a *snapshot.Agent) { a.StageStale = true }, want: "  ha-coder-1      claude  43%  idle         1m  #267     (old) planning"},
		"an old stage that is empty":  {edit: func(a *snapshot.Agent) { a.Stage, a.StageStale = "", true }, want: "  ha-coder-1      claude  43%  idle         1m  #267     (old) –"},
		"a line of exactly the width": {edit: func(a *snapshot.Agent) { a.Stage = strings.Repeat("y", 63) }, want: "  ha-coder-1      claude  43%  idle         1m  #267     yyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyy"},
		"a line past the width":       {edit: func(a *snapshot.Agent) { a.Stage = strings.Repeat("x", 200) }, want: "  ha-coder-1      claude  43%  idle         1m  #267     xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx…"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := digestSeat("ha-coder-1")
			tc.edit(&a)
			s := snapshot.Snapshot{V: snapshot.Version, At: digestNow, Team: "t", Groups: []snapshot.Group{{Name: "coder", Agents: []snapshot.Agent{a}}}}
			want := "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n" + tc.want + "\nSLOTS  not reported\n"
			assert.Equal(t, want, dashboard.Digest(s, digestNow))
		})
	}
}

// TestDigestCleansText: a seat's text is the worker's own, so a newline, an
// escape sequence or a byte that is not UTF-8 in it can neither break the
// digest's lines nor drive the boss's terminal: control characters become
// spaces and bad bytes U+FFFD, as the dashboard draws them.
func TestDigestCleansText(t *testing.T) {
	t.Parallel()
	a := digestSeat("ha-coder-1")
	a.Stage = "a\nb\x1b[31mc"
	s := snapshot.Snapshot{V: snapshot.Version, At: digestNow, Team: "t\xff", Groups: []snapshot.Group{{Name: "coder", Agents: []snapshot.Agent{a}}}}
	assert.Equal(t, "t� · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n  ha-coder-1      claude  43%  idle         1m  #267     a b [31mc\nSLOTS  not reported\n", dashboard.Digest(s, digestNow))
}

// TestDigestProject: the PRs and the slots, reported, empty or not
// reported, which is never shown as none; a team with no seat says so.
func TestDigestProject(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		project *snapshot.Project
		want    string
	}{
		"no project":                        {project: nil, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS  none\nSLOTS  not reported\n"},
		"PRs and slots not reported":        {project: &snapshot.Project{}, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS  none\nSLOTS  not reported\n"},
		"no PR open":                        {project: &snapshot.Project{PRs: []snapshot.PR{}}, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS    none open\nSEATS  none\nSLOTS  not reported\n"},
		"open PRs, in the snapshot's order": {project: &snapshot.Project{PRs: []snapshot.PR{{Number: 886, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean}, {Number: 12, CI: snapshot.CIFailure, Codex: snapshot.CodexPending, Merge: snapshot.MergeDirty}}}, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS      ci       codex     merge     checks (passed/failed/waiting)\n  #886   success  approved  clean     unknown\n  #12    failure  pending   dirty     unknown\nSEATS  none\nSLOTS  not reported\n"},
		"slots":                             {project: &snapshot.Project{Slots: &snapshot.Slots{Used: 1, Total: 2}}, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS  none\nSLOTS  1/2 used\n"},
		"slots with a hold":                 {project: &snapshot.Project{Slots: &snapshot.Slots{Used: 1, Total: 3, Held: 1}}, want: "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS  none\nSLOTS  1/3 used, 1 held\n"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := snapshot.Snapshot{V: snapshot.Version, At: digestNow, Team: "t", Project: tc.project, Groups: []snapshot.Group{{Name: "coder", Agents: []snapshot.Agent{}}}}
			assert.Equal(t, tc.want, dashboard.Digest(s, digestNow))
		})
	}
}

// TestDigestKeepsTheSnapshotOrder: the boss first, marked, then every
// group's seats in the snapshot's order, which the daemon chose (A18); the
// snapshot's time in UTC, whatever zone it came in.
func TestDigestKeepsTheSnapshotOrder(t *testing.T) {
	t.Parallel()
	s := snapshot.Snapshot{
		V: snapshot.Version, At: digestNow.In(time.FixedZone("CST", -6*60*60)), Team: "t", Boss: &snapshot.Boss{Agent: digestSeat("ha-boss")},
		Groups: []snapshot.Group{
			{Name: "qa", Agents: []snapshot.Agent{digestSeat("ha-qa-1")}},
			{Name: "coder", Agents: []snapshot.Agent{digestSeat("ha-coder-1"), digestSeat("ha-coder-2")}},
		},
	}
	assert.Equal(t, "t · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n  ha-boss (boss)  claude  43%  idle         1m  #267     planning\n  ha-qa-1         claude  43%  idle         1m  #267     planning\n  ha-coder-1      claude  43%  idle         1m  #267     planning\n  ha-coder-2      claude  43%  idle         1m  #267     planning\nSLOTS  not reported\n", dashboard.Digest(s, digestNow))
}

func TestDigestBoard(t *testing.T) {
	t.Parallel()
	page := daemon.BoardReadResult{Reader: "user", Mark: 4, Newest: 4}
	assert.Equal(t, "BOARD  user mark 4 · newest 4 · 0 unread · 0 more · no mark moved\n", dashboard.DigestBoard(page))
	page.Reader, page.Newest, page.More = "boss", 87, 3
	page.Posts = []daemon.BoardPostView{
		{Seq: 7, Channel: "team", Author: "ha-qa-1", Body: "red\nthen\tgreen"},
		{Seq: 11, Channel: "daemon", Kind: "blocked", Body: "help\x1b!"},
	}
	assert.Equal(t, "BOARD  boss mark 4 · newest 87 · 5 unread · 3 more · no mark moved\n"+
		"  7 team ha-qa-1  red then green\n  11 daemon blocked  help !\n", dashboard.DigestBoard(page))
}

// TestDigestFitsAScreen: ten previews, twelve seats with long stages
// and eight open PRs fit in 40 lines, none past DigestWidth.
func TestDigestFitsAScreen(t *testing.T) {
	t.Parallel()
	agents := make([]snapshot.Agent, 0, 11)
	for i := range 11 {
		a := digestSeat(fmt.Sprintf("ha-coder-%d", i+1))
		a.Stage = strings.Repeat("a long stage ", 30)
		agents = append(agents, a)
	}
	prs := make([]snapshot.PR, 0, 8)
	for i := range 8 {
		prs = append(prs, snapshot.PR{Number: 200 + i, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeBlocked})
	}
	s := snapshot.Snapshot{
		V: snapshot.Version, At: digestNow, Team: "t", Boss: &snapshot.Boss{Agent: digestSeat("ha-boss")},
		Project: &snapshot.Project{PRs: prs, Slots: &snapshot.Slots{Used: 2, Total: 2}},
		Groups:  []snapshot.Group{{Name: "coder", Agents: agents}},
	}
	page := daemon.BoardReadResult{Reader: "boss", Newest: 10}
	for i := range 10 {
		page.Posts = append(page.Posts, daemon.BoardPostView{
			Seq: int64(i + 1), Channel: "team", Author: "ha-qa-1", Body: strings.Repeat("é\n", 100),
		})
	}
	board := dashboard.DigestBoard(page)
	assert.Equal(t, 10, strings.Count(board, "…\n"))
	out := board + dashboard.Digest(s, digestNow)
	assert.Contains(t, out, "\n  ha-coder-11 ")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	assert.LessOrEqual(t, len(lines), 40)
	for _, l := range lines {
		assert.LessOrEqual(t, utf8.RuneCountInString(l), dashboard.DigestWidth, "%q", l)
	}
	assert.Equal(t, 120, dashboard.DigestWidth)
}

// ExampleDigest is a team like this one's, as `team digest` prints it.
func ExampleDigest() {
	s := snapshot.Snapshot{
		V: snapshot.Version, At: digestNow, Team: "herdr-agentisan",
		Project: &snapshot.Project{
			PRs: []snapshot.PR{
				{Number: 242, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean},
				{Number: 259, CI: snapshot.CISuccess, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean},
				{Number: 262, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeBlocked},
				{Number: 263, CI: snapshot.CIFailure, Codex: snapshot.CodexPending, Merge: snapshot.MergeDirty},
			},
			Slots: &snapshot.Slots{Used: 1, Total: 2},
		},
		Boss: &snapshot.Boss{Agent: snapshot.Agent{
			Name: "ha-boss", PaneID: "w1:pJN", Status: snapshot.StatusDone, Kind: "claude", Ctx: new(43), Item: "#267",
			Stage: "#267 PR 1 build under way on ha-coder-1; main 1987f5e green", IdleSince: new(digestNow.Add(-56 * time.Second)),
		}},
		Groups: []snapshot.Group{
			{Name: "coder", Agents: []snapshot.Agent{
				{Name: "ha-coder-1", PaneID: "w1:pJV", Status: snapshot.StatusWorking, Kind: "claude", Ctx: new(15), Item: "#267"},
				{
					Name: "ha-coder-2", PaneID: "w1:pJH", Status: snapshot.StatusDone, Kind: "claude", Ctx: new(0), Item: "#219", StageStale: true,
					Stage:     "#219 draft PR #262 at c2f0d4e (main 0a94a1e); loop CLEAN 5/5, validate PASS 100; CI green, ready for your review",
					IdleSince: new(digestNow.Add(-6623 * time.Second)),
				},
				{Name: "ha-coder-5", PaneID: "w1:pGT", Status: snapshot.StatusDone, Kind: "claude", Ctx: new(50), Item: "#246", Stage: "PR #266 merged as 1987f5e", IdleSince: new(digestNow.Add(-2846 * time.Second))},
			}},
			{Name: "review", Agents: []snapshot.Agent{
				{Name: "ha-review-1", PaneID: "w1:pJS", Status: snapshot.StatusDone, Kind: "codex", Ctx: new(14), Item: "#246", Stage: "review #266 at d97c3a9: no findings", IdleSince: new(digestNow.Add(-2774 * time.Second))},
			}},
			{Name: "research", Agents: []snapshot.Agent{
				{Name: "ha-research-1", PaneID: "w1:pJT", Status: snapshot.StatusIdle, Kind: "codex", Ctx: new(39), Item: "#267", Stage: "H51 delivered. Ready for H52.", IdleSince: new(digestNow.Add(-134 * time.Second))},
				{Name: "w1:pX1", Unnamed: true, Shell: true, PaneID: "w1:pX1", Status: snapshot.StatusUnknown},
			}},
		},
	}
	fmt.Print(dashboard.Digest(s, digestNow))
	// Output:
	// herdr-agentisan · snapshot 2026-12-14T22:06:00Z
	// PRS      ci       codex     merge     checks (passed/failed/waiting)
	//   #242   success  approved  clean     unknown
	//   #259   success  pending   clean     unknown
	//   #262   pending  pending   blocked   unknown
	//   #263   failure  pending   dirty     unknown
	// SEATS             agent   ctx  status     idle  item     stage
	//   ha-boss (boss)  claude  43%  done         0m  #267     #267 PR 1 build under way on ha-coder-1; main 1987f5e green
	//   ha-coder-1      claude  15%  working       –  #267     –
	//   ha-coder-2      claude   0%  done      1h50m  #219     (old) #219 draft PR #262 at c2f0d4e (main 0a94a1e); loop CLEAN…
	//   ha-coder-5      claude  50%  done        47m  #246     PR #266 merged as 1987f5e
	//   ha-review-1     codex   14%  done        46m  #246     review #266 at d97c3a9: no findings
	//   ha-research-1   codex   39%  idle         2m  #267     H51 delivered. Ready for H52.
	//   w1:pX1          shell     –  unknown       –  –        –
	// SLOTS  1/2 used
}

func TestDigestShowsCheckCounts(t *testing.T) {
	t.Parallel()
	s, err := snapshot.Decode(strings.NewReader(`{"v":1,"at":"2026-12-14T22:06:00Z","team":"app","groups":[],"project":{"prs":[
		{"number":7,"ci":"failure","codex":"approved","merge":"has_hooks","checks":{"passed":12,"failed":2,"waiting":3}},
		{"number":8,"ci":"pending","codex":"pending","merge":"clean","checks":{"passed":0,"failed":0,"waiting":0}},
		{"number":9,"ci":"pending","codex":"pending","merge":"clean"}
	]}}`))
	require.NoError(t, err)
	assert.Contains(t, dashboard.Digest(s, digestNow), "PRS      ci       codex     merge     checks (passed/failed/waiting)\n"+
		"  #7     failure  approved  has_hooks 12/2/3\n"+
		"  #8     pending  pending   clean     0/0/0\n"+
		"  #9     pending  pending   clean     unknown\n")
}

// TestDigestPRRowShowsHeadAndDraft: a PR's row ends in its head commit, cut
// to seven characters, and says when it is a draft; either is left out when
// the snapshot has none (#267).
func TestDigestPRRowShowsHeadAndDraft(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ keys, want string }{
		"a draft with its head": {keys: `,"draft":true,"head":"e829602aa1b2c3d4e5f60718293a4b5c6d7e8f90"`, want: "unknown @e829602 draft\n"},
		"a head, not a draft":   {keys: `,"head":"e829602aa1b2c3d4e5f60718293a4b5c6d7e8f90"`, want: "unknown @e829602\n"},
		"a draft with no head":  {keys: `,"draft":true`, want: "unknown draft\n"},
		"neither":               {keys: "", want: "unknown\n"},
		"a head under the cut":  {keys: `,"head":"ab12"`, want: "unknown @ab12\n"},
		"a head at the cut":     {keys: `,"head":"ab12cd3"`, want: "unknown @ab12cd3\n"},
		"a head one past it":    {keys: `,"head":"ab12cd34"`, want: "unknown @ab12cd3\n"},
		"control characters":    {keys: `,"head":"ab\u0000c\r\nd"`, want: "unknown @ab c  d\n"},
		"bytes not UTF-8":       {keys: ",\"head\":\"ab\xffcd\"", want: "unknown @ab�cd\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, err := snapshot.Decode(strings.NewReader(`{"v":1,"at":"2026-12-14T22:06:00Z","team":"app","groups":[],"project":{"prs":[
				{"number":7,"ci":"success","codex":"approved","merge":"clean"` + tc.keys + `}]}}`))
			require.NoError(t, err)
			assert.Contains(t, dashboard.Digest(s, digestNow), "  #7     success  approved  clean     "+tc.want)
		})
	}
}

func TestShortReadInDigest(t *testing.T) {
	t.Parallel()
	const notice = " (PR and seat details omitted to fit the byte limit)\n"
	const cache = "PRs cached, possibly incomplete. Snapshot time does not date checks.\n"
	s := snapshot.Snapshot{Team: "a\nb", At: digestNow}
	short, limit := dashboard.ShortReadInDigest(s)
	require.Equal(t, "a b · snapshot 2026-12-14T22:06:00Z\nPRS    not reported\nSEATS  0"+notice+"SLOTS  not reported\n"+cache, short)
	s.Project = &snapshot.Project{PRs: []snapshot.PR{}, Slots: &snapshot.Slots{Used: 1, Total: 2}}
	s.Boss = &snapshot.Boss{Agent: digestSeat("boss")}
	s.Groups = []snapshot.Group{{Agents: []snapshot.Agent{digestSeat("a")}}, {Agents: []snapshot.Agent{digestSeat("b")}}}
	short, next := dashboard.ShortReadInDigest(s)
	require.Equal(t, limit, next)
	require.Equal(t, "a b · snapshot 2026-12-14T22:06:00Z\nPRS    0\nSEATS  3"+notice+"SLOTS  1/2 used\n"+cache, short)

	// With 88 letters, crossing into UTC year 10000 forces a 120-rune
	// cut. Replacing the last two ASCII characters with … costs a byte.
	s = snapshot.Snapshot{
		Team:    strings.Repeat("a", 88),
		At:      time.Date(9999, 12, 31, 23, 0, 0, 0, time.FixedZone("west", -3600)),
		Project: &snapshot.Project{PRs: make([]snapshot.PR, 501)},
	}
	short, limit = dashboard.ShortReadInDigest(s)
	header := s.Team + " · snapshot 10000-01-01T00:00:0…\n"
	require.Equal(t, header+"PRS    501\nSEATS  0"+notice+"SLOTS  not reported\n"+cache, short)
	require.Equal(t, 358, limit)
}
