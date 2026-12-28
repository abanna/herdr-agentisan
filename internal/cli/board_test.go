package cli_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
)

// TestBoardAsksTheDaemon (A60): each board command sends its op with what
// its flags say, and nothing says who reads: the daemon tells that by the
// kernel. It prints the daemon's answer as the envelope; a board wait whose
// timeout passed exits 3, a refusal 1.
func TestBoardAsksTheDaemon(t *testing.T) {
	t.Parallel()
	const read = `{"ok":true,"data":{"project":"ha","reader":"boss","posts":[],"more":0,"mark":4,"newest":4}}`
	const woke = `{"ok":true,"data":{"project":"ha","reader":"boss","mark":4,"newest":5,"unread":1}}`
	const timedOut = `{"ok":true,"data":{"project":"ha","reader":"boss","mark":4,"newest":4,"unread":0,"timed_out":true}}`
	const refused = `{"ok":false,"error":{"code":"not_allowed","message":"only a team's boss and the user's dashboard read the board; workers may only post"}}`
	tests := map[string]struct {
		args  []string
		reply string
		sent  string
		exit  int
	}{
		"peek":                {args: []string{"board", "peek", "--after", "7", "--limit", "3"}, reply: `{"ok":true,"data":{"project":"ha","reader":"boss","posts":[]}}`, sent: `{"v":1,"op":"board.peek","args":{"after":7,"limit":3}}`},
		"read":                {args: []string{"board", "read"}, reply: read, sent: `{"v":1,"op":"board.peek","args":{"limit":50}}`},
		"read 1":              {args: []string{"board", "read", "--limit", "1"}, reply: read, sent: `{"v":1,"op":"board.peek","args":{"limit":1}}`},
		"read 200":            {args: []string{"board", "read", "--limit", "200"}, reply: read, sent: `{"v":1,"op":"board.peek","args":{"limit":200}}`},
		"peek 1":              {args: []string{"board", "peek", "--limit", "1"}, reply: read, sent: `{"v":1,"op":"board.peek","args":{"limit":1}}`},
		"read, refused":       {args: []string{"board", "read"}, reply: refused, sent: `{"v":1,"op":"board.peek","args":{"limit":50}}`, exit: 1},
		"wait":                {args: []string{"board", "wait"}, reply: woke, sent: `{"v":1,"op":"board.wait","args":{"timeout":1800000000000}}`},
		"wait after a seq":    {args: []string{"board", "wait", "--after", "3", "--timeout", "10s"}, reply: woke, sent: `{"v":1,"op":"board.wait","args":{"after":3,"timeout":10000000000}}`},
		"wait after 0, given": {args: []string{"board", "wait", "--after", "0"}, reply: woke, sent: `{"v":1,"op":"board.wait","args":{"after":0,"timeout":1800000000000}}`},
		"wait, timed out":     {args: []string{"board", "wait", "--timeout", "1m"}, reply: timedOut, sent: `{"v":1,"op":"board.wait","args":{"timeout":60000000000}}`, exit: 3},
		"wait, superseded": {
			args: []string{"board", "wait"}, reply: `{"ok":false,"error":{"code":"superseded","message":"a later board wait from the same pane took this one's place"}}`,
			sent: `{"v":1,"op":"board.wait","args":{"timeout":1800000000000}}`, exit: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, failingHerdr)
			sent := fakeDaemon(t, e, tc.reply)
			out, _, err := runOut(t, e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"}), tc.args...)
			assert.Equal(t, tc.exit, cli.ExitCode(err), "%v", err)
			assert.JSONEq(t, tc.reply, out)
			oneJSONObject(t, out)
			require.Len(t, sent, 1)
			assert.JSONEq(t, tc.sent, <-sent)
		})
	}
}

// TestExitCode: only a board wait that timed out exits 3.
func TestExitCode(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 0, cli.ExitCode(nil))
	assert.Equal(t, 1, cli.ExitCode(errors.New("refused")))
	assert.Equal(t, 3, cli.ExitCode(cli.ErrWaitTimedOut))
}

// TestBoardRefusesBeforeAsking: a command line the board commands cannot
// take, and no daemon, are refused in one JSON object, exit 1, and the
// daemon is never asked.
func TestBoardRefusesBeforeAsking(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		args   []string
		daemon bool
		code   string
	}{
		"the group alone":       {args: []string{"board"}, daemon: true, code: "bad_request"},
		"an unknown verb":       {args: []string{"board", "post", "hi"}, daemon: true, code: "bad_request"},
		"read with an argument": {args: []string{"board", "read", "ha"}, daemon: true, code: "bad_request"},
		"read with no limit":    {args: []string{"board", "read", "--limit", "many"}, daemon: true, code: "bad_request"},
		"read zero":             {args: []string{"board", "read", "--limit", "0"}, daemon: true, code: "bad_request"},
		"read equals zero":      {args: []string{"board", "read", "--limit=0"}, daemon: true, code: "bad_request"},
		"read negative":         {args: []string{"board", "read", "--limit", "-1"}, daemon: true, code: "bad_request"},
		"read past limit":       {args: []string{"board", "read", "--limit", "201"}, daemon: true, code: "bad_request"},
		"peek zero":             {args: []string{"board", "peek", "--limit", "0"}, daemon: true, code: "bad_request"},
		"peek equals zero":      {args: []string{"board", "peek", "--limit=0"}, daemon: true, code: "bad_request"},
		"peek negative":         {args: []string{"board", "peek", "--limit", "-1"}, daemon: true, code: "bad_request"},
		"peek past limit":       {args: []string{"board", "peek", "--limit", "201"}, daemon: true, code: "bad_request"},
		"read takes no reader":  {args: []string{"board", "read", "--reader", "boss"}, daemon: true, code: "bad_request"},
		"read rejects --all":    {args: []string{"board", "read", "--all"}, daemon: true, code: "bad_request"},
		"wait with an argument": {args: []string{"board", "wait", "now"}, daemon: true, code: "bad_request"},
		"wait after no seq":     {args: []string{"board", "wait", "--after", "last"}, daemon: true, code: "bad_request"},
		"wait for no duration":  {args: []string{"board", "wait", "--timeout", "a while"}, daemon: true, code: "bad_request"},
		"wait takes no project": {args: []string{"board", "wait", "--project", "ha"}, daemon: true, code: "bad_request"},
		"read with no daemon":   {args: []string{"board", "read"}, code: "daemon_unavailable"},
		"wait with no daemon":   {args: []string{"board", "wait"}, code: "daemon_unavailable"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			var asked <-chan string
			if tc.daemon {
				asked = fakeDaemon(t, e, `{"ok":true,"data":{}}`)
			}
			out, _, err := runOut(t, e.lookup(nil), tc.args...)
			assert.Equal(t, 1, cli.ExitCode(err), "a refusal exits 1")
			v := oneJSONObject(t, out)
			assert.Equal(t, false, v["ok"])
			errBody, _ := v["error"].(map[string]any)
			assert.Equal(t, tc.code, errBody["code"])
			assert.Empty(t, asked, "the daemon is never asked")
		})
	}
}

// TestBoardHelp: each command's usage and flags.
func TestBoardHelp(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	for cmd, want := range map[string][]string{
		"board read": {"herdr-agentisan board read", "--limit int", "(default 50)", "1 to 200", "--state-dir"},
		"board peek": {"herdr-agentisan board peek", "--after int", "your read mark", "kept 30 days", "2,000", "200 is the most one page holds"},
		"board wait": {"herdr-agentisan board wait", "--after int", "--timeout duration", "(default 30m0s)", "at most 6h0m0s", "exits 3", "superseded", "not_allowed", "--state-dir"},
	} {
		out, _, err := runOut(t, e.lookup(nil), append(strings.Fields(cmd), "--help")...)
		require.NoError(t, err)
		if cmd == "board read" {
			assert.NotContains(t, out, "--all")
		}
		for _, w := range want {
			assert.Contains(t, out, w, cmd)
		}
	}
}

// TestBoardPeekReadsFromTheMarkOrAfterASeq (#232): with no --after a peek
// starts at the caller's own mark, which the daemon knows, so the command
// sends no after; --after 0 is sent as 0; a negative or unreadable seq is
// refused before asking.
func TestBoardPeekReadsFromTheMarkOrAfterASeq(t *testing.T) {
	t.Parallel()
	for flags, want := range map[string]string{
		"":            `{"v":1,"op":"board.peek","args":{"limit":50}}`,
		"--limit 200": `{"v":1,"op":"board.peek","args":{"limit":200}}`,
	} {
		e := newDaemonEnv(t)
		sent := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
		_, _, err := runOut(t, e.lookup(nil), append([]string{"board", "peek"}, strings.Fields(flags)...)...)
		require.NoError(t, err, flags)
		require.Len(t, sent, 1)
		assert.JSONEq(t, want, <-sent, flags)
	}
	for _, flags := range [][]string{{"--after", "-1"}, {"--after", "oops"}, {"--after", "9223372036854775808"}, {"--after", "0", "--all"}} {
		e := newDaemonEnv(t)
		asked := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
		out, _, err := runOut(t, e.lookup(nil), append([]string{"board", "peek"}, flags...)...)
		assert.Equal(t, 1, cli.ExitCode(err))
		assert.Contains(t, out, "bad_request")
		assert.Empty(t, asked)
	}
	e := newDaemonEnv(t)
	const reply = `{"ok":false,"error":{"code":"unknown_op","message":"old daemon"}}`
	sent := fakeDaemon(t, e, reply)
	out, _, err := runOut(t, e.lookup(nil), "board", "peek", "--after", "0")
	assert.Equal(t, 1, cli.ExitCode(err))
	assert.JSONEq(t, reply, out)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"v":1,"op":"board.peek","args":{"after":0,"limit":50}}`, <-sent)
}

const waitHit = `{"ok":true,"data":{"project":"ha","reader":"boss","posts":[{"seq":6,"id":"p","body":"help"}],"through":7,"more":1,"mark":5,"newest":8,"unread":3}}`

type waitOutput struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *waitOutput) Write(p []byte) (int, error) {
	w.cancel()
	return w.Buffer.Write(p)
}

func TestWaitMarksOnlyAfterOutput(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ok", "broken stdout", "cancel after print"} {
		t.Run(mode, func(t *testing.T) {
			e := newDaemonEnvWith(t, failingHerdr)
			sent := fakeDaemon(t, e, waitHit)
			root := cli.Root()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := &waitOutput{cancel: func() {}}
			root.SetOut(out)
			if mode == "broken stdout" {
				root.SetOut(failingWriter{})
			}
			if mode == "cancel after print" {
				out.cancel = cancel
			}
			root.SetArgs([]string{"board", "wait", "--skip", "ci_passed,approved"})
			err := root.ExecuteContext(cli.WithLookupEnv(ctx, e.lookup(nil)))
			require.NotEmpty(t, sent)
			assert.JSONEq(t, `{"v":1,"op":"board.wait","args":{"timeout":1800000000000,"skip":["ci_passed","approved"]}}`, <-sent)
			if mode != "broken stdout" {
				assert.JSONEq(t, waitHit, out.String())
				oneJSONObject(t, out.String())
			}
			if mode != "ok" {
				require.Error(t, err)
				if mode == "cancel after print" {
					assert.ErrorContains(t, err, "seen")
				}
				assert.Empty(t, sent)
				return
			}
			require.NoError(t, err)
			require.Len(t, sent, 1)
			assert.JSONEq(t, `{"v":1,"op":"board.seen","args":{"upto":7,"boss_project":"ha"}}`, <-sent)
		})
	}
}

func TestWaitNeverMarksInvalidReplies(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{
		strings.Replace(waitHit, `"through":7`, `"through":9`, 1),
		strings.Replace(waitHit, `"seq":6`, `"seq":5`, 1),
		strings.Replace(waitHit, `"seq":6`, `"seq":8`, 1),
		strings.Replace(waitHit, `"boss"`, `"user"`, 1),
		`{"ok":true,"data":{"project":"ha","reader":"boss","through":7,"posts":[]}}`,
	} {
		e := newDaemonEnvWith(t, failingHerdr)
		sent := fakeDaemon(t, e, reply)
		out, _, err := runOut(t, e.lookup(nil), "board", "wait", "--skip", "approved")
		require.Error(t, err)
		assert.JSONEq(t, reply, out)
		assert.Len(t, sent, 1)
	}
	e := newDaemonEnvWith(t, failingHerdr)
	sent := fakeDaemon(t, e, waitHit)
	out, _, err := runOut(t, e.lookup(nil), "board", "wait", "--skip", "approved", "--after", "0")
	require.Error(t, err)
	assert.Contains(t, out, "bad_request")
	assert.Empty(t, sent)
}

const readPage = `{"ok":true,"data":{"project":"ha","reader":"boss","posts":[{"seq":6,"id":"p","body":"help"},{"seq":8,"id":"q","body":"done"}],"more":1,"mark":5,"newest":9,"after":5}}`

// TestBoardReadMarksOnlyAfterOutput (A81, #271): board read asks for the
// unread posts, which moves no mark, prints them, and only then marks them,
// through the last seq it printed, not the newest. A lost answer or a failed
// print marks nothing. A mark that fails, or whose answer is lost, leaves the
// printed answer alone on stdout, and the command says so and exits 1.
func TestBoardReadMarksOnlyAfterOutput(t *testing.T) {
	t.Parallel()
	const (
		peek     = `{"v":1,"op":"board.peek","args":{"limit":50}}`
		bossSeen = `{"v":1,"op":"board.seen","args":{"upto":8,"boss_project":"ha"}}`
		seen     = `{"ok":true,"data":{"project":"ha","reader":"boss","mark":8,"newest":9,"unread":1}}`
		refused  = `{"ok":false,"error":{"code":"not_allowed","message":"not this board's boss"}}`
	)
	userPage := strings.Replace(readPage, `"boss"`, `"user"`, 1)
	for name, tc := range map[string]struct {
		page, seen string // the daemon's answers; "" hangs up
		broken     bool   // stdout takes nothing
		cancel     bool   // the command is cancelled as it prints
		sent       []string
		fails      string // in the command's error; "" for exit 0
	}{
		"ok":                       {page: readPage, seen: seen, sent: []string{peek, bossSeen}},
		"the user names the team":  {page: userPage, seen: strings.Replace(seen, `"boss"`, `"user"`, 1), sent: []string{peek, `{"v":1,"op":"board.seen","args":{"upto":8,"user_project":"ha"}}`}},
		"lost answer":              {sent: []string{peek}, fails: "daemon_no_answer"},
		"broken stdout":            {page: readPage, seen: seen, broken: true, sent: []string{peek}, fails: "stderr is gone"},
		"cancelled after printing": {page: readPage, seen: seen, cancel: true, sent: []string{peek}, fails: "seen status uncertain"},
		"mark refused":             {page: readPage, seen: refused, sent: []string{peek, bossSeen}, fails: "seen status uncertain"},
		"the user's mark refused":  {page: userPage, seen: refused, sent: []string{peek, `{"v":1,"op":"board.seen","args":{"upto":8,"user_project":"ha"}}`}, fails: "seen status uncertain"},
		"mark's answer lost":       {page: readPage, sent: []string{peek, bossSeen}, fails: "seen status uncertain"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, failingHerdr)
			sent := fakeDaemonWith(t, e, func(request string) string {
				if strings.Contains(request, "board.seen") {
					return tc.seen
				}
				return tc.page
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := &waitOutput{cancel: func() {}}
			if tc.cancel {
				out.cancel = cancel
			}
			root := cli.Root()
			root.SetOut(out)
			if tc.broken {
				root.SetOut(failingWriter{})
			}
			root.SetArgs([]string{"board", "read"})
			err := root.ExecuteContext(cli.WithLookupEnv(ctx, e.lookup(nil)))
			if tc.fails == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.fails)
				assert.Equal(t, 1, cli.ExitCode(err))
			}
			require.Len(t, sent, len(tc.sent))
			for _, want := range tc.sent {
				assert.JSONEq(t, want, <-sent)
			}
			if tc.page != "" && !tc.broken {
				assert.JSONEq(t, tc.page, out.String(), "the printed answer stands")
				oneJSONObject(t, out.String())
			}
		})
	}
}

// TestBoardReadNeverMarksFirstOnAnOlderDaemon (A81, #271): whatever an older
// daemon refuses, this command never sends it the read that marks before it
// answers, so nothing is marked that was not printed.
func TestBoardReadNeverMarksFirstOnAnOlderDaemon(t *testing.T) {
	t.Parallel()
	refusal := func(code string) string {
		return `{"ok":false,"error":{"code":"` + code + `","message":"an older daemon"}}`
	}
	for name, tc := range map[string]struct {
		page, seen string
		asked      int
		fails      string
	}{
		"no boss_project before #296":       {page: readPage, seen: refusal("bad_request"), asked: 2, fails: "seen status uncertain"},
		"no peek from the mark before #276": {page: refusal("bad_request"), asked: 1, fails: "bad_request"},
		"no peek before #257":               {page: refusal("unknown_op"), asked: 1, fails: "unknown_op"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, failingHerdr)
			sent := fakeDaemonWith(t, e, func(request string) string {
				if strings.Contains(request, "board.seen") {
					return tc.seen
				}
				return tc.page
			})
			out, _, err := runOut(t, e.lookup(nil), "board", "read")
			require.ErrorContains(t, err, tc.fails)
			assert.JSONEq(t, tc.page, out)
			require.Len(t, sent, tc.asked)
			for range tc.asked {
				assert.NotContains(t, <-sent, "board.read")
			}
		})
	}
}

// TestBoardReadMarksNothingOnAnEmptyPage (A81): with no unread post there is
// nothing to mark.
func TestBoardReadMarksNothingOnAnEmptyPage(t *testing.T) {
	t.Parallel()
	const reply = `{"ok":true,"data":{"project":"ha","reader":"boss","posts":[],"more":0,"mark":4,"newest":4,"after":4}}`
	e := newDaemonEnvWith(t, failingHerdr)
	sent := fakeDaemon(t, e, reply)
	out, _, err := runOut(t, e.lookup(nil), "board", "read")
	require.NoError(t, err)
	assert.JSONEq(t, reply, out)
	require.Len(t, sent, 1, "no board.seen")
	assert.JSONEq(t, `{"v":1,"op":"board.peek","args":{"limit":50}}`, <-sent)
}

// TestBoardReadNeverMarksAnInvalidPage: a page that is not unread posts in
// order is printed, and marked by none of its seqs.
func TestBoardReadNeverMarksAnInvalidPage(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]string{
		"at the mark":     strings.Replace(readPage, `"seq":6`, `"seq":5`, 1),
		"out of order":    strings.Replace(readPage, `"seq":6`, `"seq":8`, 1),
		"past the newest": strings.Replace(readPage, `"newest":9`, `"newest":7`, 1),
		"no id":           strings.Replace(readPage, `"id":"p"`, `"id":""`, 1),
		"no project":      strings.Replace(readPage, `"project":"ha"`, `"project":""`, 1),
		"no such reader":  strings.Replace(readPage, `"boss"`, `"worker"`, 1),
		"no body":         strings.Replace(readPage, `"body":"help"`, `"body":""`, 1),
		"a negative more": strings.Replace(readPage, `"more":1`, `"more":-1`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, failingHerdr)
			sent := fakeDaemon(t, e, reply)
			out, _, err := runOut(t, e.lookup(nil), "board", "read")
			require.ErrorContains(t, err, "not marked seen")
			assert.JSONEq(t, reply, out)
			assert.Len(t, sent, 1)
		})
	}
}
