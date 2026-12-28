package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
	"github.com/abanna/herdr-agentisan/skills"
)

// TestSkillInstall: skill install prints the skill's absolute folder, which
// holds the page and both references, none naming the bundle's Python
// helpers; a second install is refused, nonzero, and so is a missing flag.
func TestSkillInstall(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	out, err := run(t, "skill", "install", "--project-dir", project)
	require.NoError(t, err)
	dir := filepath.Join(project, ".claude", "skills", "herdr-workforce")
	assert.Equal(t, dir+"\n", out)
	for _, name := range []string{"SKILL.md", "references/boss-loop.md", "references/messaging.md"} {
		raw, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the test's own temp tree
		require.NoError(t, err)
		assert.NotRegexp(t, `agentisan\.herdr|from agentisan|import agentisan|herdr_send\.py|workforce\.py`, string(raw), name)
	}
	_, err = run(t, "skill", "install", "--project-dir", project)
	require.ErrorIs(t, err, skillinstall.ErrOccupied)
	_, err = run(t, "skill", "install")
	require.Error(t, err)
}

func TestSkillLeavesTheFileTools(t *testing.T) {
	t.Parallel()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	front, _, ok := strings.Cut(string(page), "\n---\n")
	require.True(t, ok && strings.HasPrefix(front, "---\nname: herdr-workforce\n"))
	assert.NotContains(t, front, "disallowed-tools")
	shift := skillSection(t, "## Hand off your own session (D7, A7)")
	assert.Contains(t, shift, "blocks no tool")
	assert.Regexp(t, "Use your file tools.*briefs.*checkpoints", strings.Join(strings.Fields(shift), " "))
}

func TestSkillAsksWhatALeavingWorkerLeaves(t *testing.T) {
	t.Parallel()
	_, step, ok := strings.Cut(skillSection(t, "## Shrink the team"), "\n3. ")
	require.True(t, ok)
	step, _, ok = strings.Cut(step, "\n4. Run `worker retire")
	require.True(t, ok)
	before, _, ok := strings.Cut(step, "`herdr-agentisan handoff ready`")
	require.True(t, ok)
	before = strings.Join(strings.Fields(before), " ")
	assert.Regexp(t, "checkpoint.*every file.*scratch path.*only copy.*running", before)
	assert.Regexp(t, "Before either.*marks ready.*retires.*pane-dependent.*finished.*safely handed off", before)
}

// skillSection is SKILL.md's section under heading, up to the next "## ".
func skillSection(t *testing.T, heading string) string {
	t.Helper()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(page), heading+"\n")
	require.True(t, ok, "SKILL.md has no %s", heading)
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

// TestSkillNeverRepeatsAfterAnUnknownOutcome: no request carries a key, so
// after an unknown outcome the skill repeats none of the commands that
// change the team, draws no conclusion from what it reads afterwards, and
// holds back only the group or worker concerned.
func TestSkillNeverRepeatsAfterAnUnknownOutcome(t *testing.T) {
	t.Parallel()
	section := skillSection(t, "## After an unknown outcome")
	assert.Contains(t, section, "unknown outcome of `team up`, `worker spawn`,\n`worker retire` or `send`")
	assert.Contains(t, section, "never run it again")
	assert.Contains(t, section, "The rest of the team goes on")
	for _, permit := range []string{"may run it again", "repeat `team up`", "Spawn only", "Settled after"} {
		assert.NotContains(t, section, permit)
	}
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	assert.NotContains(t, string(page), "it arrived")
	assert.Contains(t, skillSection(t, "## Read the result"), "never by `herdr agent prompt`, whatever it says")
	assert.NotContains(t, skillSection(t, "## Read the result"), "Nothing ran")
	assert.Contains(t, skillSection(t, "## Refusals"), "a billed request")
	assert.Contains(t, skillSection(t, "## Refusals"), "tell the user a request may have been")
	assert.Contains(t, skillSection(t, "## Refusals"), "A coder `worker spawn`")
	assert.NotContains(t, skillSection(t, "## Run a command"), "wins over the task packet's preference")
	assert.Contains(t, skillSection(t, "## Run a command"), "must agree (else `provider_mismatch`)")
}

// TestSkillBoardLoopSkipsASeqSeenBefore (A81, #271): a board read marks only
// what it printed, so a post can come twice. The loop and its table skip a seq
// acted on before, a failed read is only run again, and output lost after it
// was printed is paged with the binary's own board peek and flag. The section
// on a lost board read is gone, and nothing links to it.
func TestSkillBoardLoopSkipsASeqSeenBefore(t *testing.T) {
	t.Parallel()
	loop, result := skillSection(t, "### The loop"), skillSection(t, "### Read the result")
	loop, _, _ = strings.Cut(loop, "\n### ")
	result, _, _ = strings.Cut(result, "\n### ")
	loop, result = strings.Join(strings.Fields(loop), " "), strings.Join(strings.Fields(result), " ") // however the page wraps
	assert.Contains(t, loop, "Record each `seq` you act on")
	assert.Contains(t, loop, "skip a post whose")
	assert.Contains(t, result, "skip a `seq` you already acted on")
	assert.Contains(t, loop, "With no such `seq`, tell the user that posts may be missing")
	for _, section := range []string{loop, result} {
		assert.Contains(t, section, "check](#availability-board-loop) again. If it passes, the read marked nothing", "only a command that prints before it marks")
		assert.Contains(t, section, "finite budget")
		assert.Contains(t, section, "after an `ok` answer")
		assert.Contains(t, section, "If the same page comes back a second time, stop and tell the user", "a mark refused every time ends the loop")
	}
	m := regexp.MustCompile("`herdr-agentisan (board peek [^`]*)`").FindStringSubmatch(loop)
	require.Len(t, m, 2, "the loop pages lost output with board peek")
	peek, flags, err := cli.Root().Find(strings.Fields(m[1]))
	require.NoError(t, err)
	assert.Equal(t, "--after", flags[0])
	assert.NotNil(t, peek.Flags().Lookup("after"))
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	assert.NotContains(t, strings.ToLower(string(page)), "lost board read")
	assert.NotContains(t, string(page), "#a-lost-board-read")
	assert.NotContains(t, string(page), "the mark is written before the answer")
	assert.Equal(t, 2, strings.Count(strings.Join(strings.Fields(string(page)), " "), "marked nothing"), "said in the loop and its table alone, each behind the check")
}

func TestSkillTeachesTheFilteredWait(t *testing.T) {
	t.Parallel()
	loop, _, _ := strings.Cut(skillSection(t, "### The loop"), "\n### ")
	loop = strings.Join(strings.Fields(loop), " ")
	assert.Regexp(t, "exit 0 with `--skip`[^.]*data[.]posts[^.]*no `board read`", loop)
	assert.Regexp(t, "plain wait[^.]*board read[^.]*more.*Restart the same wait", loop)
	assert.Regexp(t, "lose the output[^.]*--skip[^.]*board peek", loop)
	assert.Regexp(t, "--skip` exits 1[^.]*ok[^.]*act on its posts", loop)
	result := skillSection(t, "### Read the result")
	assert.Regexp(t, "[|] 0 [|].*--skip.*data[.]posts.*board read.*Restart the same wait", result)
	assert.Regexp(t, "[|] 1 [|].*--skip.*ok.*act on them", result)
	page, _, _ := strings.Cut(skillSection(t, "### Run the wait"), "\n### ")
	run := strings.Join(strings.Fields(page), " ")
	assert.Regexp(t, "Only the boss.*Leave out a kind.*Messages.*split posts.*turn_ended.*ctx_soft.*always wake", run)
	assert.Regexp(t, "data[.]posts.*no `board read`.*Restart the same wait", run)
	assert.Regexp(t, "data[.]more.*may skip", run)
	assert.Regexp(t, "skipped posts.*board peek.*bad_request.*run the plain wait", run)
	m := regexp.MustCompile("(?m)^herdr-agentisan (board wait .*--skip.*)$").FindStringSubmatch(page)
	require.Len(t, m, 2, "the page gives no wait that skips routine posts, so every CI pass wakes its boss")
	e := newDaemonEnvWith(t, failingHerdr)
	sent := fakeDaemon(t, e, waitHit)
	_, _, err := runOut(t, e.lookup(nil), strings.Fields(m[1])...)
	require.NoError(t, err)
	require.Len(t, sent, 2, "the wait, then its own mark")
	var wait struct {
		Op   string                  `json:"op"`
		Args daemon.BoardWaitRequest `json:"args"`
	}
	require.NoError(t, json.Unmarshal([]byte(<-sent), &wait))
	assert.Equal(t, daemon.OpBoardWait, wait.Op)
	require.NotNil(t, wait.Args.Skip)
	assert.ElementsMatch(t, []string{"ci_passed", "approved"}, *wait.Args.Skip)
	assert.True(t, notice.ValidSkip(*wait.Args.Skip), "the daemon refuses %v", *wait.Args.Skip)
	assert.Contains(t, <-sent, daemon.OpBoardSeen)
}

// oldBoardReadHelp is board read's help at 202a781, the last build whose
// daemon marked posts read before the command printed them.
const oldBoardReadHelp = "Reads your team's board as its boss, or as the user from the dashboard in the\n" +
	"boss's tab: the posts after your read mark, oldest first, and moves the mark\n" +
	"past them, so each is read once; more says how many are left. With --all, the\n" +
	"newest posts instead, newest first, read or not, and no mark moves."

// TestSkillChecksTheCommandPrintsBeforeItMarks (A81, #271): a page can be
// installed beside an older command, whose daemon marks before it answers, so
// a failed read there can lose posts. Before the first read the page has the
// boss find words in board read's help that only a command that prints first
// has. An installed page outlives its build: never drop them from the help.
func TestSkillChecksTheCommandPrintsBeforeItMarks(t *testing.T) {
	t.Parallel()
	check := strings.Join(strings.Fields(strings.SplitN(skillSection(t, "### Availability (board loop)"), "\n### ", 2)[0]), " ")
	m := regexp.MustCompile("`board read --help [|] cat` must say `([^`]+)`").FindStringSubmatch(check)
	require.Len(t, m, 2, "the page names no words to find")
	help, err := run(t, "board", "read", "--help")
	require.NoError(t, err)
	assert.Contains(t, help, m[1], "this build passes the check")
	assert.NotContains(t, oldBoardReadHelp, m[1], "an older command fails it")
	assert.Contains(t, check, "Do not run `board read` or start the loop until it is updated")
	assert.Contains(t, check, "tell the user", "the boss does not stop in silence")
	assert.Contains(t, check, "posts after the last `seq` you acted on may be marked read unseen")
}

// Read the running mode, but keep watching even if the file says typed.
func TestSkillBoardLoopIgnoresTheConfiguration(t *testing.T) {
	t.Parallel()
	loop := skillSection(t, "## Board loop")
	assert.Contains(t, loop, "whatever the configuration says")
	assert.Contains(t, loop, "herdr-agentisan daemon health --json")
	assert.Contains(t, loop, "changed_at")
	assert.Contains(t, loop, "delivery is unknown")
	for _, gone := range []string{"applies only when", "config resolve --config-dir", "so no post is missed", "notices.delivery` is `board`"} {
		assert.NotContains(t, loop, gone)
	}
}

// TestSkillRetireClearsAnOldMark: retire --after-handoff closes on any
// handoff mark, which an earlier rotation can have left, so the skill clears
// the mark once a handoff ready the worker ran has settled (its re-ask
// window, budget and exchange), and goes on only on "ready": false.
func TestSkillRetireClearsAnOldMark(t *testing.T) {
	t.Parallel()
	shrink := skillSection(t, "## Shrink the team")
	assert.NotContains(t, shrink, "only after the worker's")
	assert.Contains(t, shrink, "`herdr-agentisan handoff ready <id> --clear`")
	assert.Contains(t, shrink, "`ok` with `\"ready\": false`")
	assert.Contains(t, shrink, "only a member `team status` lists with `\"recorded\": true`")
	assert.Contains(t, shrink, "cannot reach the daemon")
	assert.Contains(t, shrink, "shows the worker `idle` or `done`")
	assert.Contains(t, shrink, "then run `herdr-agentisan handoff ready <id>`")
	settled := daemon.NotReadyWindow + daemon.OpBudget(daemon.OpHandoffReady, nil) + 5*time.Second
	assert.Contains(t, shrink, fmt.Sprintf("wait %d s", int(settled.Seconds())))
}

// TestSkillSaysHowLostSeatsAreCleared: after a crash or a restart a dead
// seat is a lost row, but a lost row's worker can still be working, so the
// skill has the boss confirm it stopped before retiring the row (#217).
func TestSkillSaysHowLostSeatsAreCleared(t *testing.T) {
	t.Parallel()
	shrink := strings.Join(strings.Fields(skillSection(t, "## Shrink the team")), " ")
	assert.Contains(t, shrink, "check each `lost` row under `unbound` in `team status`: its worker may still be working")
	assert.Contains(t, shrink, "First confirm it has stopped and left nothing to hand off. "+
		"If unsure, retire nothing and tell the user. Otherwise run `worker retire <id>` "+
		"by that row's logical id without `--after-handoff`, never by pane id.")
	assert.Contains(t, shrink, "Close the tab `data.message` names by hand only if it is empty.")
}

// TestSkillBossShiftHoldsNoMessages: nothing holds a boss's messages across
// a manual shift, so the skill promises no queue; the successor reconciles
// from the board and the workers, paging the board to its end, and tells the
// user.
func TestSkillBossShiftHoldsNoMessages(t *testing.T) {
	t.Parallel()
	shift := skillSection(t, "## Hand off your own session (D7, A7)")
	assert.NotContains(t, shift, "messages to the boss queue")
	assert.NotContains(t, shift, "brings later ones")
	for _, step := range []string{"reads the checkpoint again", "does not record as handled", "add to it each post", "Nothing holds messages to the boss", "`herdr-agentisan board peek --after", "only after it acknowledges", "outstanding work", "tells the user", "returns again"} {
		assert.Contains(t, shift, step)
	}
	keep := regexp.MustCompile(`while a page holds (\d+) posts`).FindStringSubmatch(shift)
	require.Len(t, keep, 2, "the takeover names no page size to go on at")
	assert.Equal(t, strconv.Itoa(store.MaxBoardRead), keep[1])
	assert.Contains(t, shift, "--after <the checkpoint's board seq> --limit "+keep[1]+"`", "the takeover asks for the page size it goes on at")
	msg, err := skills.FS.ReadFile("herdr-workforce/references/messaging.md")
	require.NoError(t, err)
	assert.NotContains(t, string(msg), "survives a handoff")
}

// TestSkillWaitsForNoNotice: the configuration can switch off every context
// notice but the ceiling's, and no answer shows what the running daemon
// sends, so the skill reads ctx from team status and waits for no notice.
func TestSkillWaitsForNoNotice(t *testing.T) {
	t.Parallel()
	notices := skillSection(t, "## Context notices (D7)")
	assert.NotContains(t, notices, "Until the daemon sends notices")
	assert.Contains(t, notices, "`notices.skip`")
	assert.Contains(t, notices, "never wait for a notice")
	assert.Contains(t, notices, "`\"ctx\": null`")
}

// TestSkillBoardLoopChecksWhatTheWaitAnnounced: another reader in the
// boss's tab can read as the boss (A60) and no answer names what it took,
// only that the mark moved, so the loop states that limit and tells the
// user at each session start.
func TestSkillBoardLoopChecksWhatTheWaitAnnounced(t *testing.T) {
	t.Parallel()
	loop := skillSection(t, "### The loop")
	assert.Contains(t, loop, "No answer names what was taken")
	assert.Contains(t, loop, "At each\n  session start, tell the user so")
}

// TestSkillRetireRuleNamesTheStatusField: the skill retires only a member
// team status lists with "recorded": true, the field workforce.Member
// encodes for a live row binding the pane.
func TestSkillRetireRuleNamesTheStatusField(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(workforce.Member{Recorded: true})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"recorded":true`)
	assert.Contains(t, skillSection(t, "## Shrink the team"), "`\"recorded\": true`")
}

// TestSkillSupersededIsNoObserver: a boss's wait is superseded by any wait
// as the same boss, from any pane, and no answer shows that the other one runs for the boss,
// so the boss starts its own again, and on a second supersede tells the
// user and reports blocked (boss-loop.md's bounded observer).
func TestSkillSupersededIsNoObserver(t *testing.T) {
	t.Parallel()
	loop := skillSection(t, "## Board loop")
	for _, gone := range []string{"another wait of yours took over", "a later wait of yours is running", "from your pane", "in your pane"} {
		assert.NotContains(t, loop, gone)
	}
	assert.Contains(t, loop, "no answer shows that it runs for you")
	assert.Contains(t, loop, "another wait as your team's boss, from any pane,")
	assert.Contains(t, loop, "superseded again")
}
