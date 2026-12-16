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

// TestSkillSettleTimesMatchTheDaemon: a lost board read waits out the
// daemon's re-ask window, board read's own budget (daemon.OpBudget) and the
// 5 s exchange (internal/daemon's ioTimeout), rounded up by less than a
// minute, before its recovery reads the mark.
func TestSkillSettleTimesMatchTheDaemon(t *testing.T) {
	t.Parallel()
	m := regexp.MustCompile(`Wait (\d+) s from when the lost read ended`).FindStringSubmatch(skillSection(t, "### A lost board read"))
	require.Len(t, m, 2, "A lost board read names no wait")
	secs, err := strconv.Atoi(m[1])
	require.NoError(t, err)
	least := daemon.NotReadyWindow + daemon.OpBudget(daemon.OpBoardRead, nil) + 5*time.Second
	settled := time.Duration(secs) * time.Second
	assert.GreaterOrEqual(t, settled, least)
	assert.Less(t, settled, least+time.Minute)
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

// TestSkillLostBoardReadClaimsNoCoverage: a board read can move the mark
// and still answer an error, and the board prunes posts, so every failed
// read but a refused one goes to the recovery, which pages every post above
// L with the binary's own board peek and flags, at most a read's limit a page.
func TestSkillLostBoardReadClaimsNoCoverage(t *testing.T) {
	t.Parallel()
	loop := skillSection(t, "## Board loop")
	assert.Contains(t, loop, "| 1 | `board read`: any `error.code` but `bad_request` or `daemon_unavailable` |")
	assert.NotContains(t, loop, "`board read`: `error.code` is `daemon_no_answer`")
	lost := skillSection(t, "### A lost board read")
	assert.NotContains(t, lost, "covers every lost post")
	assert.NotContains(t, lost, "took nothing")
	warn, wait := strings.Index(lost, "Tell the user now that posts after `L` may be missing"), strings.Index(lost, "Wait 25 s")
	assert.True(t, warn >= 0 && warn < wait, "the warning comes before the recovery, which can itself fail")
	assert.Contains(t, lost, "within a finite budget")
	assert.NotContains(t, lost, "`M`")
	assert.NotContains(t, lost, "board read --all")
	assert.Contains(t, lost, "skip a post a later `board read` returns again")
	m := regexp.MustCompile("`herdr-agentisan (board peek [^`]*)`").FindStringSubmatch(lost)
	require.Len(t, m, 2, "the recovery pages with board peek")
	peek, flags, err := cli.Root().Find(strings.Fields(m[1]))
	require.NoError(t, err)
	assert.Equal(t, []string{"--after", "L", "--limit", strconv.Itoa(store.MaxBoardRead)}, flags)
	assert.True(t, peek.Flags().Lookup("after") != nil && peek.Flags().Lookup("limit") != nil)
}

// TestSkillBoardLoopIgnoresTheConfiguration: no answer shows the running
// daemon's delivery (config resolve reads the file, daemon health has no
// such field) and the board ops do not check it, so the board loop runs
// whatever the configuration says; the board drops posts, so nothing
// promises that no post is missed.
func TestSkillBoardLoopIgnoresTheConfiguration(t *testing.T) {
	t.Parallel()
	loop := skillSection(t, "## Board loop")
	assert.Contains(t, loop, "whatever the configuration says")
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

// TestSkillBossShiftHoldsNoMessages: nothing holds a boss's messages across
// a manual shift, so the skill promises no queue; the successor reconciles
// from the board and the workers, paging as the lost read does, and tells
// the user.
func TestSkillBossShiftHoldsNoMessages(t *testing.T) {
	t.Parallel()
	shift := skillSection(t, "## Hand off your own session (D7, A7)")
	assert.NotContains(t, shift, "messages to the boss queue")
	assert.NotContains(t, shift, "brings later ones")
	for _, step := range []string{"reads the checkpoint again", "does not record as handled", "add to it each post", "Nothing holds messages to the boss", "`herdr-agentisan board peek --after", "only after it acknowledges", "outstanding work", "tells the user", "returns again"} {
		assert.Contains(t, shift, step)
	}
	keep := regexp.MustCompile(`while a page holds (\d+) posts`).FindStringSubmatch(skillSection(t, "### A lost board read"))
	require.Len(t, keep, 2, "step 3 names no page size to go on at")
	assert.Equal(t, strconv.Itoa(store.MaxBoardRead), keep[1])
	assert.Contains(t, shift, "--after <the checkpoint's board seq> --limit "+keep[1]+"`", "the takeover pages at the size step 3 goes on at")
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
