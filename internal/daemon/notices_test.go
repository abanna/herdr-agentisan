package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/logging"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/settings"
)

// failAgents makes agent.list fail, or answer again.
func (th *teamHerdr) failAgents(fail bool) {
	th.mu.Lock()
	defer th.mu.Unlock()
	th.agentsErr = fail
}

// turned is agent.list's entry for pane, named name, in its terminal of
// liveTabs, with its last turn's end at seq (nil for none).
func turned(pane, name string, seq any) map[string]any {
	a := named(pane, name)
	a["terminal_id"] = "term_" + pane
	if seq != nil {
		a["completion_seq"] = seq
	}
	return a
}

// noticeMsg is one notice message as the log sink writes it.
type noticeMsg struct {
	Project string   `json:"project"`
	Notices []string `json:"notices"`
}

// noticesIn are the notice messages in logs, in order.
func noticesIn(logs *lockedLog) []noticeMsg {
	var out []noticeMsg
	for line := range strings.Lines(logs.String()) {
		var e struct {
			Msg string `json:"message"`
			noticeMsg
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Msg == "notice" {
			out = append(out, e.noticeMsg)
		}
	}
	return out
}

// noticeLines are every line of every notice message in logs.
func noticeLines(logs *lockedLog) []string {
	var out []string
	for _, m := range noticesIn(logs) {
		out = append(out, m.Notices...)
	}
	return out
}

// noticesConfig is a config dir naming the live team (liveConfig), whose
// shared file sets [notices] body.
func noticesConfig(t *testing.T, body string) string {
	t.Helper()
	return liveConfig(t, "[notices]\n"+body)
}

// noticeRun runs a daemon on th with config dir cfg, its log in logs,
// written as `daemon run` writes daemon.log: JSON at info, scrubbed.
func noticeRun(t *testing.T, th *teamHerdr, cfg string, logs *lockedLog) {
	t.Helper()
	o := teamOpts(t, shortDir(t), th, cfg)
	logger, err := logging.New(logs, "info", "json")
	require.NoError(t, err)
	o.Logger = logger
	serving(t, o, th.fakeHerdr)
}

// waitLine waits for a notice line holding want, and returns how many do.
func waitLine(t *testing.T, logs *lockedLog, want string) int {
	t.Helper()
	count := func() int {
		return len(slices.DeleteFunc(noticeLines(logs), func(l string) bool { return !strings.Contains(l, want) }))
	}
	if !assert.Eventually(t, func() bool { return count() > 0 }, ready, 5*time.Millisecond, "no notice %q in %v", want, noticeLines(logs)) {
		t.Fatalf("the daemon's log:\n%s", logs.String())
	}
	return count()
}

const startLine = "agentisan: the daemon started; turns that ended while it was down are not reported"

const firstTeamStart = startLine + ". Run herdr-agentisan team check --project " + liveProject

// A different project's history leaves the hint in place on each start.
func TestStartHintOnEveryStartUntilAWorker(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	execDB(t, dir, th, "UPDATE workers SET project = 'ha-other', status = 'retired', retired_at = 1")
	o := teamOpts(t, dir, th, haNotices(t, ""))
	o.Poll = time.Hour
	for range 2 {
		r := serving(t, o, th.fakeHerdr)
		assert.Equal(t, "[agentisan] notices:\n"+startLine+". Run herdr-agentisan team check --project ha", p.next(t).Text)
		r.cancel()
		require.NoError(t, r.wait(t, ready))
	}
	execDB(t, dir, th, "UPDATE workers SET project = 'ha'")
	serving(t, o, th.fakeHerdr)
	assert.Equal(t, "[agentisan] notices:\n"+startLine, p.next(t).Text)
}

func TestStartHintOnTheBoard(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	th.setAgents(named("w14:p1", "ha-boss"))
	p, dir := newPrompter(th), shortDir(t)
	var logs lockedLog
	o := teamOpts(t, dir, th, haNotices(t, "[projects.ha.notices]\ndelivery = \"board\"\n"))
	o.Logger, o.Poll = zerolog.New(&logs), time.Hour
	serving(t, o, th.fakeHerdr)
	waitLine(t, &logs, "the daemon started")
	assert.Equal(t, []string{startLine + ". Run herdr-agentisan team check --project ha"},
		query(t, paths(t, dir, th.fakeHerdr).DB, "SELECT body FROM board_posts"))
	assert.Empty(t, p.all())
}

func TestStartHintRequiresReadableWorkerHistory(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	execDB(t, dir, th, "ALTER TABLE workers RENAME TO workers_away")
	var logs lockedLog
	o := teamOpts(t, dir, th, haNotices(t, ""))
	o.Logger, o.Poll = zerolog.New(&logs), time.Hour
	serving(t, o, th.fakeHerdr)
	waitLine(t, &logs, "the daemon started")
	assert.Equal(t, []string{startLine}, noticeLines(&logs))
	assert.Contains(t, logs.String(), "start notice: cannot read worker history")
}

// TestNoticesReachTheLog is A44's part 1 end to end on herdrtest: the
// first poll tells each team the daemon started; a turn's end, a worker
// turning blocked and one leaving each reach daemon.log as a notice, once,
// under the message a boss follows.
func TestNoticesReachTheLog(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wJ:p1", liveShort+"-boss", nil), turned("wN:p1", "pee01", nil), turned("wY:p1", "", 3))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)

	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	require.Equal(t, []noticeMsg{{Project: liveProject, Notices: []string{firstTeamStart}}}, noticesIn(&logs),
		"the first poll is the baseline: no blocked pane or ready agent is told")

	th.setPane("wN:p1", "agent_status", "done")
	th.setAgents(turned("wJ:p1", liveShort+"-boss", 9), turned("wN:p1", "pee01", 7), turned("wY:p1", "", 3))
	waitLine(t, &logs, "pee01 finished a turn · ctx 40%")

	th.setPane("wN:p1", "agent_status", "blocked")
	waitLine(t, &logs, "pee01 is blocked · ctx 40%")

	panes := th.listedPanes()
	th.setPanes(slices.DeleteFunc(panes, func(p map[string]any) bool { return p["pane_id"] == "wY:p1" }))
	waitLine(t, &logs, "pane wY:p1 left the team")

	polled(t, th.srv, 3)
	assert.Equal(t, []string{
		firstTeamStart,
		"pee01 finished a turn · ctx 40%",
		"pee01 is blocked · ctx 40%",
		"pane wY:p1 left the team",
	}, noticeLines(&logs), "each once; the boss's own turn is not told")
}

// TestNoticesWaitOutAFailedAgentList: a turn that ends while agent.list
// fails is told once agent.list answers again, not before, and not twice.
func TestNoticesWaitOutAFailedAgentList(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", 1))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)

	th.failAgents(true)
	th.setAgents(turned("wN:p1", "pee01", 2))
	require.Eventually(t, func() bool { return strings.Count(logs.String(), "team poll: list agents") >= 2 }, ready, 5*time.Millisecond)
	assert.Len(t, noticeLines(&logs), 1, "nothing is compared while agent.list fails")

	th.failAgents(false)
	waitLine(t, &logs, "finished a turn")
	polled(t, th.srv, 3)
	assert.Equal(t, 1, waitLine(t, &logs, "finished a turn"), "told once")
}

// TestNoticesFollowTheConfig: a team's skipped kinds are never told, and
// its gap holds the next message back.
func TestNoticesFollowTheConfig(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", 1))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "skip = [\"started\", \"turn_ended\"]\ngap = 0\n"), &logs)
	polled(t, th.srv, 2)
	th.setAgents(turned("wN:p1", "pee01", 2))
	polled(t, th.srv, 2)
	th.setPane("wN:p1", "agent_status", "blocked")
	waitLine(t, &logs, "pee01 is blocked")
	assert.Equal(t, []string{"pee01 is blocked · ctx 40%"}, noticeLines(&logs))

	slow := newTeamHerdr(t)
	var slowLogs lockedLog
	noticeRun(t, slow, noticesConfig(t, "gap = 3600\n"), &slowLogs)
	waitLine(t, &slowLogs, "the daemon started")
	slow.setPane("wN:p1", "agent_status", "blocked")
	polled(t, slow.srv, 3)
	assert.Len(t, noticesIn(&slowLogs), 1, "inside the gap the blocked notice waits")
}

func TestNoticeDefaultsWhenConfigIsFixedDuringStartup(t *testing.T) {
	t.Parallel()
	cfg := noticesConfig(t, "gap = -1\n")
	th := newTeamHerdr(t)
	th.setAgents(named("wN:p1", "pee01"))
	th.setToken("wN:p1", "ctx", "56")
	var logs lockedLog
	o := teamOpts(t, shortDir(t), th, cfg)
	o.Now = func() time.Time { return t0 }
	repaired := make(chan error, 1)
	// Notices and rotation have read the broken file. The team poll will
	// start after this log event and read the repaired file.
	o.Logger = zerolog.New(&logs).Hook(zerolog.HookFunc(func(_ *zerolog.Event, _ zerolog.Level, msg string) {
		if strings.HasPrefix(msg, "rotation: cannot read settings.") {
			repaired <- os.WriteFile(filepath.Join(cfg, settings.FileName), []byte("schema_version = 1\n"+liveTOML), 0o600)
		}
	}))
	serving(t, o, th.fakeHerdr)
	select {
	case err := <-repaired:
		require.NoError(t, err)
	case <-time.After(ready):
		t.Fatal("the daemon did not report the failed rotation settings read")
	}
	waitLine(t, &logs, "pee01 is at 56% context (soft: 55%)")
	assert.Contains(t, logs.String(), "notices: cannot read settings")
	assert.Equal(t, liveProject, noticesIn(&logs)[0].Project)

	th.setPane("wN:p1", "agent_status", "blocked")
	polled(t, th.srv, 3)
	assert.Len(t, noticesIn(&logs), 1, "the blocked notice waits inside the default gap")
}

// TestNoticesQueueOneNoticePerBoss replaces part 1's rule that nothing is
// queued (A44): while the boss is away, every message the poll flushes for
// it is appended to its one queued notice, from the daemon, which holds
// them all, oldest first; daemon.log has each message as well, each naming
// that notice. The same in a team whose boss and worker are Codex
// (NERD-5507): Watch tells a Codex worker's turn and block, and the boss
// gets one notice, by its name, whatever agent it runs.
func TestNoticesQueueOneNoticePerBoss(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"claude", "codex"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			th := newTeamHerdr(t)
			th.setAgents(turned("wN:p1", "pee01", 1))
			th.setPane("wJ:p1", "agent", kind)
			th.setPane("wN:p1", "agent", kind)
			var logs lockedLog
			dir := shortDir(t)
			o := teamOpts(t, dir, th, noticesConfig(t, "gap = 0\n"))
			logger, err := logging.New(&logs, "info", "json")
			require.NoError(t, err)
			o.Logger = logger
			serving(t, o, th.fakeHerdr)
			waitLine(t, &logs, "the daemon started")
			polled(t, th.srv, 2)
			th.setAgents(turned("wN:p1", "pee01", 2))
			waitLine(t, &logs, "pee01 finished a turn")
			th.setPane("wN:p1", "agent_status", "blocked")
			waitLine(t, &logs, "pee01 is blocked")
			polled(t, th.srv, 2)
			assert.Equal(t, []string{"boss ag-boss daemon agentisan queued " + strings.Join([]string{
				"[agentisan] notices:",
				firstTeamStart,
				"pee01 finished a turn · ctx 40%",
				"pee01 is blocked · ctx 40%",
			}, "\n")}, query(t, paths(t, dir, th.fakeHerdr).DB,
				"SELECT recipient_kind || ' ' || recipient || ' ' || sender_kind || ' ' || sender || ' ' || state || ' ' || body FROM messages"),
				"no agent named ag-boss is in the boss's tab, so the one notice waits")

			var inboxes []string
			appended := []bool{}
			for line := range strings.Lines(logs.String()) {
				var e struct {
					Msg      string `json:"message"`
					Inbox    string `json:"inbox"`
					Appended bool   `json:"appended"`
				}
				if json.Unmarshal([]byte(line), &e) == nil && e.Msg == "notice" {
					inboxes, appended = append(inboxes, e.Inbox), append(appended, e.Appended)
				}
			}
			require.Len(t, inboxes, 3)
			assert.NotEmpty(t, inboxes[0])
			assert.Equal(t, []string{inboxes[0], inboxes[0], inboxes[0]}, inboxes, "each message went into the one notice")
			assert.Equal(t, []bool{false, true, true}, appended)
		})
	}
}

// haNotices is a config dir with the tabs team ha and body appended.
func haNotices(t *testing.T, body string) string {
	t.Helper()
	repo := t.TempDir()
	marker := filepath.Join(repo, filepath.FromSlash(settings.BundleMarker))
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o750))
	require.NoError(t, os.WriteFile(marker, []byte("1\n"), 0o600))
	return configDir(t, fmt.Sprintf("[projects.ha]\nrepo = %q\nshort = \"ha\"\nlayout = \"tabs\"\n[projects.ha.groups.coder]\nworkers = 1\nslots = 2\n", repo)+body)
}

// TestNoticeLineShape pins the line a boss greps daemon.log for (A44): its
// exact keys, level info, the team's project, the lines, the boss they are
// for and the inbox message they went into.
func TestNoticeLineShape(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	var logs lockedLog
	noticeRun(t, th, haNotices(t, "[notices]\ngap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	th.setPane("w14:p2", "agent_status", "blocked")
	waitLine(t, &logs, "pane w14:p2 is blocked")
	var raw string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "is blocked") {
			raw = line
		}
	}
	var e map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &e), raw)
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range e {
			if !yield(k) {
				return
			}
		}
	})
	assert.Equal(t, []string{"appended", "boss", "inbox", "level", "message", "notices", "project", "time"}, keys, raw)
	assert.Equal(t, "info", e["level"])
	assert.Equal(t, "notice", e["message"])
	assert.Equal(t, "ha", e["project"])
	assert.Equal(t, []any{"pane w14:p2 is blocked · ctx 31%"}, e["notices"])
	assert.Equal(t, "ha-boss", e["boss"])
	assert.Len(t, e["inbox"], 26, "the inbox message's ULID")
	assert.IsType(t, true, e["appended"])
}

// TestNoticeLineSaysWhatWasDropped: a message cut for size says how many
// notices it lost, under dropped; one that lost none has no such key.
func TestNoticeLineSaysWhatWasDropped(t *testing.T) {
	t.Parallel()
	var logs lockedLog
	logger, err := logging.New(&logs, "info", "json")
	require.NoError(t, err)
	o := daemon.Options{Logger: logger, Now: time.Now, Team: &daemon.TeamOptions{}}
	st := scratchStore(t)
	bosses := map[string]string{"ha": "ha-boss"}
	require.NoError(t, daemon.InboxNotice(o, st, bosses, notice.Message{Project: "ha", Lines: []string{"a"}, Dropped: 3}))
	require.NoError(t, daemon.InboxNotice(o, st, bosses, notice.Message{Project: "ha", Lines: []string{"b"}}))
	ls := slices.Collect(strings.Lines(logs.String()))
	require.Len(t, ls, 2)
	assert.Contains(t, ls[0], `"dropped":3`)
	assert.NotContains(t, ls[1], `"dropped"`)
}

// failingSink refuses every message.
type failingSink struct{}

func (failingSink) Send(context.Context, notice.Message) (int, error) {
	return 0, errors.New("refused")
}

// orderSink records each send, and whether the ack had run by then.
type orderSink struct {
	acked, sentBeforeAck *bool
}

func (s orderSink) Send(_ context.Context, m notice.Message) (int, error) {
	*s.sentBeforeAck = !*s.acked
	return len(m.Lines), nil
}

// TestNoticesSettleOnlyWhatTheSinkAccepted is Stage 3's flush rule: a
// notice is acknowledged only after the sink accepted its message, and a
// refused message acknowledges nothing.
func TestNoticesSettleOnlyWhatTheSinkAccepted(t *testing.T) {
	t.Parallel()
	o := daemon.Options{Logger: zerolog.Nop(), Now: func() time.Time { return time.Unix(0, 0) }}
	acked := false
	n := notice.Notice{Project: "ha", Subject: "p1", Kind: notice.Blocked, Text: "p1 is blocked", Ack: func() { acked = true }}

	b := notice.NewBatcher(notice.Configs{})
	b.Add(time.Unix(0, 0), []notice.Notice{n})
	daemon.FlushNotices(o, b, failingSink{})
	assert.False(t, acked, "a refused message acknowledges nothing")

	sentBeforeAck := false
	b = notice.NewBatcher(notice.Configs{})
	b.Add(time.Unix(0, 0), []notice.Notice{n})
	daemon.FlushNotices(o, b, orderSink{acked: &acked, sentBeforeAck: &sentBeforeAck})
	assert.True(t, sentBeforeAck, "the sink had it before the ack ran")
	assert.True(t, acked)
}

// TestNoticesDropARepeat: after an unblock, the next block is news even
// inside the default 300 s window. Further polls add no more lines.
func TestNoticesDropARepeat(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", 1))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	th.setPane("wN:p1", "agent_status", "blocked")
	waitLine(t, &logs, "pee01 is blocked")
	th.setPane("wN:p1", "agent_status", "working")
	waitLine(t, &logs, "pee01 is no longer blocked")
	th.setPane("wN:p1", "agent_status", "blocked")
	polled(t, th.srv, 3)
	assert.Equal(t, 2, waitLine(t, &logs, "pee01 is blocked"))
}

// TestNoticesFollowEachProjectsTable: a project's own [projects.<p>.notices]
// applies to its team only.
func TestNoticesFollowEachProjectsTable(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	var logs lockedLog
	noticeRun(t, th, haNotices(t, liveTOML+"[projects.ha.notices]\nskip = [\"blocked\"]\n[notices]\ngap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	th.setPane("w14:p2", "agent_status", "blocked")
	th.setPane("wN:p1", "agent_status", "blocked")
	waitLine(t, &logs, "is blocked · ctx 40%")
	polled(t, th.srv, 3)
	for _, m := range noticesIn(&logs) {
		if m.Project == "ha" {
			assert.NotContains(t, strings.Join(m.Notices, "\n"), "is blocked", "ha skips blocked")
		}
	}
}

// TestNoticesTellAnAgentExiting: an agent that exits while its pane stays
// open, a plain shell now that agent.list no longer names, is told as the
// worker leaving the team, once, with the ctx it last reported.
func TestNoticesTellAnAgentExiting(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", 1))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	th.setPane("wN:p1", "agent", nil)
	th.setPane("wN:p1", "agent_status", "unknown")
	th.setAgents()
	assert.Equal(t, 1, waitLine(t, &logs, "pee01's agent exited (pane wN:p1) · ctx 40%"))
	polled(t, th.srv, 3)
	assert.Equal(t, 1, waitLine(t, &logs, "agent exited"), "told once")
}

// TestNoticesTellAFreshUnknownAtTheTwentiethPoll: an agent pane unknown from
// the daemon's first poll is told at the 20th Observe the poll makes, not the
// 19th or the 21st, and once (A44's addendum). The poll is held at its
// workspace.list, which only the poll asks, once a poll, before it observes,
// so the count is exact at any load: held at the 20th poll, 19 Observes ran
// and nothing was told; held at the 21st, 20 ran and exactly one notice was.
func TestNoticesTellAFreshUnknownAtTheTwentiethPoll(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", nil))
	th.setPane("wN:p1", "agent_status", "unknown")
	var calls atomic.Int32
	holds := map[int32]chan struct{}{20: make(chan struct{}), 21: make(chan struct{})}
	reached := make(chan int32, 2)
	th.mu.Lock()
	th.onCall = func(method string) {
		if method != "workspace.list" {
			return
		}
		n := calls.Add(1)
		if hold, ok := holds[n]; ok {
			reached <- n
			<-hold
		}
	}
	th.mu.Unlock()
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	t.Cleanup(func() { // lets a held poll go, before the daemon stops
		for _, hold := range holds {
			select {
			case <-hold:
			default:
				close(hold)
			}
		}
	})
	unknown := func() int {
		n := 0
		for _, l := range noticeLines(&logs) {
			if strings.Contains(l, "status is unknown") {
				n++
			}
		}
		return n
	}
	wait := func() int32 {
		select {
		case n := <-reached:
			return n
		case <-time.After(30 * time.Second):
			t.Fatal("the poll never reached its hold")
			return 0
		}
	}
	require.Equal(t, int32(20), wait())
	assert.Zero(t, unknown(), "19 polls observed: nothing told yet")
	close(holds[20])
	require.Equal(t, int32(21), wait())
	assert.Equal(t, 1, unknown(), "the 20th poll told it")
	close(holds[21])
	polled(t, th.srv, 30)
	assert.Equal(t, 1, unknown(), "told once")
}

// TestNoticesKeepTheTwoPollRuleForAKnownAgent: an agent pane seen idle that
// turns unknown is told at its second unknown poll, A44's rule, not its first
// or the 20th, and once. Held at workspace.list, a poll has read its panes
// already, so a status set there is the next poll's: the count is exact at
// any load.
func TestNoticesKeepTheTwoPollRuleForAKnownAgent(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(turned("wN:p1", "pee01", nil))
	th.setPane("wN:p1", "agent_status", "idle")
	var calls atomic.Int32
	var armed atomic.Bool
	reached := make(chan int32, 2)
	release := make(chan struct{})
	th.mu.Lock()
	th.onCall = func(method string) {
		if method != "workspace.list" {
			return
		}
		n := calls.Add(1)
		if armed.Load() {
			reached <- n
			<-release
		}
	}
	th.mu.Unlock()
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	t.Cleanup(func() { // lets a held poll go, before the daemon stops
		armed.Store(false)
		close(release)
	})
	unknown := func() int {
		n := 0
		for _, l := range noticeLines(&logs) {
			if strings.Contains(l, "status is unknown") {
				n++
			}
		}
		return n
	}
	wait := func() int32 {
		select {
		case n := <-reached:
			return n
		case <-time.After(30 * time.Second):
			t.Fatal("the poll never reached its hold")
			return 0
		}
	}
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 3)
	armed.Store(true)
	held := wait() // this poll read the pane idle
	th.setPane("wN:p1", "agent_status", "unknown")
	for _, step := range []struct {
		told int
		why  string
	}{
		{0, "the idle poll observed"},
		{0, "one unknown poll observed: nothing told yet"},
		{1, "the second unknown poll told it"},
	} {
		release <- struct{}{}
		held++
		require.Equal(t, held, wait())
		assert.Equal(t, step.told, unknown(), step.why)
	}
	armed.Store(false)
	release <- struct{}{}
	polled(t, th.srv, 5)
	assert.Equal(t, 1, unknown(), "told once")
}

// TestNoticesTellNoExitForAFailedAgentList: a live worker herdr knows only
// by name reads as a shell on a poll whose agent.list failed; it is never
// told as exited, and its pane's real close is told.
func TestNoticesTellNoExitForAFailedAgentList(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setPane("wN:p1", "agent", nil)
	th.setAgents(turned("wN:p1", "pee01", 1))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "gap = 0\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 2)
	th.failAgents(true)
	require.Eventually(t, func() bool { return strings.Count(logs.String(), "team poll: list agents") >= 2 }, ready, 5*time.Millisecond)
	th.failAgents(false)
	polled(t, th.srv, 2)
	th.setPanes(slices.DeleteFunc(th.listedPanes(), func(p map[string]any) bool { return p["pane_id"] == "wN:p1" }))
	waitLine(t, &logs, "pee01 left the team (pane wN:p1)")
	assert.NotContains(t, strings.Join(noticeLines(&logs), "\n"), "agent exited")
}

// TestRetiredAttentionTableIsWarnedOfOnce: a configuration that still holds
// [notices.attention] loads its teams, and the daemon logs one warning naming
// the table when it reads its settings at start, never at a poll.
func TestRetiredAttentionTableIsWarnedOfOnce(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wN:p1", "pee01"))
	var logs lockedLog
	noticeRun(t, th, noticesConfig(t, "[notices.attention]\nafter = 600\n"), &logs)
	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 3)
	assert.Equal(t, 1, strings.Count(logs.String(), "notices.attention (shared, "), logs.String())
	warned := 0
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "notices.attention (shared, ") && strings.Contains(line, `"level":"warn"`) {
			warned++
		}
	}
	assert.Equal(t, 1, warned, "at warn level")
}
