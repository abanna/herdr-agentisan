package cli_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/fang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/config"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// wake runs board wait --wake as Claude's Stop hook does: its exit status,
// its stdout, and the stderr the entrypoint prints for its error.
func wake(t *testing.T, e daemonEnv, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	root := cli.Root()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(`{"session_id":"s1","hook_event_name":"Stop","stop_hook_active":false}`))
	root.SetArgs(append([]string{"board", "wait", "--wake"}, args...))
	ctx := config.Into(t.Context(), config.Config{})
	err := root.ExecuteContext(cli.WithLookupEnv(cli.WithLineage(ctx, testLineage), e.lookup(env)))
	if err != nil {
		cli.PrintError(&errOut, fang.Styles{}, err)
	}
	return cli.ExitCode(err), out.String(), errOut.String()
}

// TestWakeExitsTwoWhenPostsWait (ADR-001 A90, #361): exit 2 with one line on
// stderr is what makes Claude Code wake the boss with that line; the daemon
// is told the session.
func TestWakeExitsTwoWhenPostsWait(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{"project":"ha","reader":"boss","mark":3,"newest":5,"unread":2}}`)
	code, stdout, stderr := wake(t, e, nil)
	require.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "[agentisan] 2 unread on your team's board. Run: herdr-agentisan board read\n", stderr)
	assert.JSONEq(t, `{"v":1,"op":"board.wait","args":{"wake":"s1","after":0}}`, <-asked)
}

// TestWakeIsSilentOutsideABossPane (A90): the hook runs in every Claude
// session of the machine, so anywhere but in a boss's pane, outside herdr
// included, it says nothing and exits 0.
func TestWakeIsSilentOutsideABossPane(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env  map[string]string
		code string
	}{
		"a worker's pane":            {code: "not_allowed"},
		"a newer hook waits":         {code: "superseded"},
		"a Claude outside any herdr": {env: map[string]string{"HERDR_SOCKET_PATH": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			asked := fakeDaemonWith(t, e, func(string) string {
				if tc.code == "superseded" {
					newerHook(t, e)
				}
				return fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"no"}}`, tc.code)
			})
			code, stdout, stderr := wake(t, e, tc.env)
			assert.Equal(t, 0, code)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
			assert.Len(t, asked, map[bool]int{true: 1}[tc.env == nil])
		})
	}
}

// newerHook leaves the stamp of a newer hook in the note of the one session
// whose hook runs on e.
func newerHook(t *testing.T, e daemonEnv) {
	t.Helper()
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	assert.NoError(t, err)
	notes, err := filepath.Glob(filepath.Join(paths.Dir, "wake", "*"))
	assert.NoError(t, err)
	if assert.Len(t, notes, 1) {
		assert.NoError(t, os.WriteFile(notes[0], fmt.Append(nil, time.Now().Add(time.Hour).UnixNano(), " 0 0"), 0o600))
	}
}

// TestWakeTakesNoOtherWaitFlag (A90): a hook that asks for more is refused
// where its user sees it, never run as another wait.
func TestWakeTakesNoOtherWaitFlag(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--after", "3"}, {"--skip", "ci_passed"}, {"--timeout", "1m"}, {"now"}} {
		e := newDaemonEnv(t)
		asked := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
		code, stdout, _ := wake(t, e, nil, args...)
		assert.Equal(t, 1, code, args)
		assert.Contains(t, stdout, "bad_request", args)
		assert.Empty(t, asked, args)
	}
}

// TestPrintErrorKeepsOtherErrors: only a wake's line is printed bare.
func TestPrintErrorKeepsOtherErrors(t *testing.T) {
	t.Parallel()
	var got, want bytes.Buffer
	err := errors.New("refused")
	cli.PrintError(&got, fang.Styles{}, err)
	fang.DefaultErrorHandler(&want, fang.Styles{}, err)
	require.NotEmpty(t, want.String())
	assert.Equal(t, want.String(), got.String())
	assert.Equal(t, 2, cli.ExitCode(fmt.Errorf("%w x", daemon.ErrPostsWait)))
}

// The installed hook still runs board wait --wake with the old payload.
// Only the identity on the daemon request changes when Claude names itself.
func TestExistingWakeHookNamesItsClaude(t *testing.T) {
	t.Parallel()
	stat := report.SystemStat()
	if stat == nil {
		t.Skip("no process table reader")
	}
	self, err := stat(os.Getpid())
	require.NoError(t, err)
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{"newest":1,"unread":1}}`)
	code, stdout, stderr := wake(t, e, map[string]string{"CLAUDE_PID": strconv.Itoa(os.Getpid())})
	require.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "[agentisan] 1 unread on your team's board. Run: herdr-agentisan board read\n", stderr)
	assert.JSONEq(t, fmt.Sprintf(`{"v":1,"op":"board.wait","args":{"wake":"claude %d %d","after":0}}`, os.Getpid(), self.Start), <-asked)
}

func TestWakeFallsBackToTheConversation(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]map[string]string{
		"missing": nil,
		"bad":     {"CLAUDE_PID": "+23"},
		"gone":    {"CLAUDE_PID": "2147483647"},
		"init":    {"CLAUDE_PID": "1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			asked := fakeDaemon(t, e, `{"ok":false,"error":{"code":"not_allowed","message":"typed"}}`)
			code, stdout, stderr := wake(t, e, env)
			assert.Zero(t, code)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
			assert.JSONEq(t, `{"v":1,"op":"board.wait","args":{"wake":"s1","after":0}}`, <-asked)
		})
	}
}

func TestManualBoardWaitIgnoresClaudePID(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{"newest":1,"unread":1}}`)
	_, _, err := runOut(t, e.lookup(map[string]string{"CLAUDE_PID": strconv.Itoa(os.Getpid())}), "board", "wait")
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1,"op":"board.wait","args":{"timeout":1800000000000}}`, <-asked)
}
