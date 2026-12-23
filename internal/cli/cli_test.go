package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/config"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/logging"
	"github.com/abanna/herdr-agentisan/internal/plugin"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// run executes a fresh command tree with args and returns combined output.
// Cobra writes both streams to the buffer we set.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()

	root := cli.Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)

	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

// TestRootIsNamedAfterTheRepository: herdr invokes the plugin by the binary
// name in its manifest, and `--help` is how an agent discovers the tool, so
// the root must carry the repository's name and none of the template's.
func TestRootIsNamedAfterTheRepository(t *testing.T) {
	t.Parallel()

	root := cli.Root()
	assert.Equal(t, "herdr-agentisan", root.Name())
	for _, sub := range root.Commands() {
		assert.NotEqual(t, "notes", sub.Name(), "the template's notes tree must be gone")
	}
}

func TestVersionCommand(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		args  []string
		check func(t *testing.T, out string)
	}{
		"plain text names version and commit": {
			args: []string{"version"},
			check: func(t *testing.T, out string) {
				t.Helper()
				assert.Contains(t, out, config.Version)
				assert.Contains(t, out, config.Commit)
			},
		},
		"--json is machine-readable": {
			args: []string{"version", "--json"},
			check: func(t *testing.T, out string) {
				t.Helper()
				var got map[string]string
				require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
				assert.Equal(t, config.Version, got["version"])
				assert.Equal(t, config.Commit, got["commit"])
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := run(t, tc.args...)
			require.NoError(t, err)
			tc.check(t, out)
		})
	}
}

// TestVersionRejectsUnexpectedArguments: herdr passes a fixed argv from the
// manifest, so anything extra is a manifest or caller bug and must fail loudly
// rather than be ignored.
func TestVersionRejectsUnexpectedArguments(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"positional argument":        {"version", "extra"},
		"unknown flag":               {"version", "--bogus"},
		"flag-like operand after --": {"version", "--", "--json"},
		"argument with whitespace":   {"version", "two words"},
		"non-UTF-8 argument":         {"version", "a\xffb"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := run(t, args...)
			require.Error(t, err)
		})
	}
}

// TestEveryCommandIsDocumented guards the help text agents read to discover
// the tool: a command with no Short renders as a blank line in `--help`.
func TestEveryCommandIsDocumented(t *testing.T) {
	t.Parallel()

	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		assert.NotEmptyf(t, c.Short, "command %q has no Short description", c.CommandPath())
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(cli.Root())
}

// TestTwoTreesDoNotShareFlagState guards against binding a flag to a
// package-level variable: cobra writes to the address it is given, so a global
// would make two trees in one process overwrite each other's flag. This
// surfaced as cross-test contamination only when the suite ran in parallel.
func TestTwoTreesDoNotShareFlagState(t *testing.T) {
	t.Parallel()

	versionOf := func(root *cobra.Command) *cobra.Command {
		t.Helper()
		c, _, err := root.Find([]string{"version"})
		require.NoError(t, err)
		return c
	}
	a, b := versionOf(cli.Root()), versionOf(cli.Root())

	require.NoError(t, a.Flags().Set("json", "true"))

	assert.Equal(t, "true", a.Flags().Lookup("json").Value.String())
	assert.Equal(t, "false", b.Flags().Lookup("json").Value.String(),
		"setting one tree's --json must not leak into another")
}

// pingCtx injects an environment pointing at srv, so the command never sees
// the developer's real HERDR_SOCKET_PATH.
func pingCtx(t *testing.T, socket string) context.Context {
	t.Helper()
	return cli.WithLookupEnv(t.Context(), func(k string) (string, bool) {
		if k == "HERDR_SOCKET_PATH" && socket != "" {
			return socket, true
		}
		return "", false
	})
}

func runCtx(ctx context.Context, args ...string) (string, error) {
	root := cli.Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

func toastReply(shown bool, reason string) herdrtest.Handler {
	return func(herdrtest.Request) herdrtest.Reply {
		return herdrtest.Reply{Result: map[string]any{"type": "notification_show", "shown": shown, "reason": reason}}
	}
}

func TestActionPing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		shown  bool
		reason string
		args   []string
		check  func(t *testing.T, out string)
	}{
		"shown, text": {
			shown: true, reason: "shown", args: []string{"action", "ping"},
			check: func(t *testing.T, out string) { t.Helper(); assert.Contains(t, out, "notification shown") },
		},
		"declined, text names the reason": {
			shown: false, reason: "rate_limited", args: []string{"action", "ping"},
			check: func(t *testing.T, out string) { t.Helper(); assert.Contains(t, out, "rate_limited") },
		},
		"json": {
			shown: true, reason: "shown", args: []string{"action", "ping", "--json"},
			check: func(t *testing.T, out string) {
				t.Helper()
				assert.JSONEq(t, `{"shown":true,"reason":"shown"}`, out)
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, toastReply(tc.shown, tc.reason))

			out, err := runCtx(pingCtx(t, srv.Path), tc.args...)
			require.NoError(t, err)
			tc.check(t, out)
			reqs := srv.Requests()
			require.Len(t, reqs, 1)
			assert.Equal(t, "notification.show", reqs[0].Method)
		})
	}
}

// No command uses the invocation context or event payload (#317).
func TestCommandsIgnoreTheInvocationContext(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]map[string]string{
		"a context cut short": {"HERDR_PLUGIN_CONTEXT_JSON": "{"},
		"a retyped field":     {"HERDR_PLUGIN_CONTEXT_JSON": `{"workspace_id":{"id":"w1"}}`},
		"an event not JSON":   {"HERDR_PLUGIN_EVENT_JSON": "nope"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, toastReply(true, "shown"))
			out, err := runCtx(cli.WithLookupEnv(t.Context(), e.lookup(env)), "action", "ping")
			require.NoError(t, err)
			assert.Contains(t, out, "notification shown")
		})
	}
}

func TestActionPingRejectsArguments(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{
		"positional":   {"action", "ping", "extra"},
		"unknown flag": {"action", "ping", "--bogus"},
		"unknown verb": {"action", "pong"},
		"bare group":   {"action"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, toastReply(true, "shown"))
			_, err := runCtx(pingCtx(t, srv.Path), args...)
			require.Error(t, err)
			assert.Empty(t, srv.Requests(), "a rejected invocation must not reach herdr")
		})
	}
}

func TestActionPingOutsideHerdrFailsClearly(t *testing.T) {
	t.Parallel()

	_, err := runCtx(pingCtx(t, ""), "action", "ping")
	require.ErrorIs(t, err, herdr.ErrNoSocket)
	assert.ErrorContains(t, err, "HERDR_SOCKET_PATH")
}

func TestActionPingSurfacesHerdrErrors(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, func(herdrtest.Request) herdrtest.Reply {
		return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "internal", Message: "boom"}}
	})

	_, err := runCtx(pingCtx(t, srv.Path), "action", "ping")
	require.ErrorIs(t, err, herdr.ErrAPI)
}

// reportCtx injects a pane environment pointing at socket and a debug logger
// writing to logs. Empty values stay unset, so a test never sees the
// developer's real HERDR_SOCKET_PATH or HERDR_PANE_ID and cannot push a token
// into a live pane.
func reportCtx(t *testing.T, socket, pane string, logs *bytes.Buffer) context.Context {
	t.Helper()
	env := map[string]string{}
	if socket != "" {
		env["HERDR_SOCKET_PATH"] = socket
	}
	if pane != "" {
		env["HERDR_PANE_ID"] = pane
	}
	logger, err := logging.New(logs, "debug", "json")
	require.NoError(t, err)
	ctx := logging.Into(t.Context(), logger)
	ctx = cli.WithLineage(ctx, testLineage)
	return cli.WithLookupEnv(ctx, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
}

// testLineage stands in for the reporting process's lineage, so a test never
// matches panes against the real process table: report (5000) -> statusline
// (4999) -> claude (900) -> pane shell (600).
func testLineage() *report.Lineage {
	procs := map[int]report.Stat{
		5000: {PPID: 4999, Start: 90}, 4999: {PPID: 900, Start: 90}, 900: {PPID: 600, Start: 50}, 600: {PPID: 1, Start: 40},
	}
	return report.ReadLineage(5000, func(pid int) (report.Stat, error) {
		s, ok := procs[pid]
		if !ok {
			return report.Stat{}, errors.New("no such process")
		}
		return s, nil
	})
}

// paneHerdr answers like a herdr whose only pane, current, runs the test
// lineage's shell and is also reachable as each of aliases.
func paneHerdr(current string, aliases ...string) herdrtest.Handler {
	known := map[string]bool{current: true}
	for _, a := range aliases {
		known[a] = true
	}
	return func(r herdrtest.Request) herdrtest.Reply {
		var params struct {
			PaneID string `json:"pane_id"`
		}
		_ = json.Unmarshal(r.Params, &params)
		switch {
		case r.Method == "pane.list":
			return herdrtest.Reply{Result: map[string]any{"type": "pane_list", "panes": []map[string]any{{"pane_id": current}}}}
		case !known[params.PaneID]:
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "pane_not_found", Message: "pane not found"}}
		case r.Method == "pane.process_info":
			return herdrtest.Reply{Result: map[string]any{"type": "pane_process_info", "process_info": map[string]any{"pane_id": current, "shell_pid": 600}}}
		default:
			return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
		}
	}
}

// runReport executes `report statusline` with stdin and returns everything the
// command wrote to stdout and stderr together.
func runReport(ctx context.Context, stdin string, args ...string) (string, error) {
	root := cli.Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"report", "statusline"}, args...))
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

// stampedCtx checks a report's ctx_at, the command's own clock's stamp,
// between before and now (A61), and returns the params without it, for the
// rest to be compared exactly.
func stampedCtx(t *testing.T, params []byte, before time.Time, want string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(params, &m))
	tokens, _ := m["tokens"].(map[string]any)
	raw, _ := tokens[report.CtxAtKey].(string)
	at, ok := report.ParseCtxAt(raw)
	require.True(t, ok, "ctx_at is Unix milliseconds: %q", raw)
	assert.False(t, at.Before(before.Truncate(time.Millisecond)), "stamped during the report")
	assert.False(t, at.After(time.Now()), "stamped during the report")
	stamp := ""
	if want != "" {
		stamp = raw
	}
	assert.Equal(t, want, tokens["ctx_window"])
	assert.Equal(t, stamp, tokens["ctx_window_at"])
	delete(tokens, "ctx_window")
	delete(tokens, "ctx_window_at")
	assert.Empty(t, tokens["usage"], "none reported, or a Codex's: cleared (#280)")
	delete(tokens, "usage")
	delete(tokens, report.CtxAtKey)
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return string(out)
}

const statusline426 = `{"model":{"display_name":"Opus"},"context_window":{"used_percentage":42.6}}`

func TestReportStatuslinePushesCtx(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, paneHerdr("w14:p1"))
	var logs bytes.Buffer

	before := time.Now()
	out, err := runReport(reportCtx(t, srv.Path, "w14:p1", &logs), statusline426+"\n")
	require.NoError(t, err)
	assert.Empty(t, out, "the statusline runs this on every refresh: it must print nothing")

	reqs := srv.Requests()
	require.Len(t, reqs, 2, "check the pane runs this process, then report")
	assert.Equal(t, "pane.process_info", reqs[0].Method)
	assert.Equal(t, "pane.report_metadata", reqs[1].Method)
	assert.JSONEq(t, `{"pane_id":"w14:p1","source":"agentisan","tokens":{"ctx":"43"},"ttl_ms":180000}`, stampedCtx(t, reqs[1].Params, before, ""))
	assert.Contains(t, logs.String(), `"ctx":43`)
}

// TestReportStatuslineLogsWhereAStalePaneReported: the debug log names both
// the stale HERDR_PANE_ID and the pane ctx actually landed on, which is the
// evidence the live check reads.
func TestReportStatuslineLogsWhereAStalePaneReported(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, paneHerdr("wN:p2"))
	var logs bytes.Buffer

	out, err := runReport(reportCtx(t, srv.Path, "wP:p1", &logs), statusline426)
	require.NoError(t, err)
	assert.Empty(t, out)

	var reported []string
	for _, r := range srv.Requests() {
		if r.Method == "pane.report_metadata" {
			reported = append(reported, string(r.Params))
		}
	}
	require.Len(t, reported, 1)
	assert.Contains(t, reported[0], `"pane_id":"wN:p2"`)
	assert.Contains(t, logs.String(), `"pane":"wP:p1"`)
	assert.Contains(t, logs.String(), `"reported_to":"wN:p2"`)
}

// TestReportStatuslineReadsTheLineageOnce: the lineage is read when the
// command runs, before herdr is asked anything, because the statusline
// backgrounds the report and may exit at any moment after.
func TestReportStatuslineReadsTheLineageOnce(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, paneHerdr("w14:p1"))
	var logs bytes.Buffer
	reads := 0
	ctx := cli.WithLineage(reportCtx(t, srv.Path, "w14:p1", &logs), func() *report.Lineage {
		reads++
		assert.Empty(t, srv.Requests(), "the lineage must be read before any herdr call")
		return testLineage()
	})

	_, err := runReport(ctx, statusline426)
	require.NoError(t, err)
	assert.Equal(t, 1, reads)
	assert.Len(t, srv.Requests(), 2)
}

// TestReportStatuslineDoesNothing covers every case the issue says must do
// nothing: exit 0, no herdr call, and no output at all, so a statusline that
// forgot the redirect still renders cleanly. The socket points at herdrtest
// wherever it is set, so "no herdr call" is observed, not assumed.
func TestReportStatuslineDoesNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		noSocket bool
		pane     string
		stdin    string
		want     error
	}{
		"HERDR_SOCKET_PATH unset": {noSocket: true, pane: "w1:p1", stdin: statusline426, want: report.ErrNotInPane},
		"HERDR_PANE_ID unset":     {stdin: statusline426, want: report.ErrNotInPane},
		"percentage missing":      {pane: "w1:p1", stdin: `{"context_window":{}}`, want: report.ErrNoContext},
		"percentage malformed":    {pane: "w1:p1", stdin: `{"context_window":{"used_percentage":"42%"}}`, want: report.ErrMalformed},
		"stdin empty":             {pane: "w1:p1", stdin: "", want: report.ErrMalformed},
		"percentage out of range": {pane: "w1:p1", stdin: `{"context_window":{"used_percentage":101}}`, want: report.ErrMalformed},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, func(herdrtest.Request) herdrtest.Reply {
				return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
			})
			socket := srv.Path
			if tc.noSocket {
				socket = ""
			}
			var logs bytes.Buffer

			out, err := runReport(reportCtx(t, socket, tc.pane, &logs), tc.stdin)
			require.NoError(t, err)
			assert.Empty(t, out)
			assert.Empty(t, srv.Requests(), "no herdr call")
			assert.Contains(t, logs.String(), tc.want.Error(), "the reason goes to the debug log")
		})
	}
}

// TestReportStatuslineReadsTheRealLineageByDefault: with no reader injected
// (or a nil one), the command reads the real process table. The fake pane's
// shell is this test binary, so where the OS has a process table reader
// (Linux, darwin) the lineage proves the pane is ours; elsewhere there is no
// lineage and the report trusts HERDR_PANE_ID.
func TestReportStatuslineReadsTheRealLineageByDefault(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		if r.Method == "pane.process_info" {
			return herdrtest.Reply{Result: map[string]any{"type": "pane_process_info", "process_info": map[string]any{"pane_id": "w14:p1", "shell_pid": os.Getpid()}}}
		}
		return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
	})
	var logs bytes.Buffer

	_, err := runReport(cli.WithLineage(reportCtx(t, srv.Path, "w14:p1", &logs), nil), statusline426)
	require.NoError(t, err)

	want := []string{"pane.process_info", "pane.report_metadata"}
	if report.SystemStat() == nil {
		want = []string{"pane.report_metadata"}
	}
	var got []string
	for _, r := range srv.Requests() {
		got = append(got, r.Method)
	}
	assert.Equal(t, want, got)
	assert.Contains(t, logs.String(), `"reported_to":"w14:p1"`)
}

// TestReportStatuslineAnchorsOnCLAUDE_PID: the default reader passes the
// command's environment to SelfLineage, so CLAUDE_PID reaches the pane even
// for a report whose own parents no longer do. The fake pane's foreground job
// is an older process outside this test's lineage, named by CLAUDE_PID.
func TestReportStatuslineAnchorsOnCLAUDE_PID(t *testing.T) {
	t.Parallel()
	stat := report.SystemStat()
	if stat == nil {
		t.Skip("no process table to read a lineage from")
	}
	own := report.SelfLineage(func(string) (string, bool) { return "", false })
	stranger := 0
	in := map[int]bool{}
	for _, p := range own.Procs {
		in[p.PID] = true
	}
	// /proc lists Linux's pids; darwin's are tried one by one up to PID_MAX.
	var pids []int
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			if pid, err := strconv.Atoi(e.Name()); err == nil {
				pids = append(pids, pid)
			}
		}
	} else {
		for pid := 2; pid < 100_000; pid++ {
			pids = append(pids, pid)
		}
	}
	for _, pid := range pids {
		if pid <= 1 || in[pid] {
			continue
		}
		if s, err := stat(pid); err == nil && s.Start <= own.Procs[0].Start {
			stranger = pid
			break
		}
	}
	if stranger == 0 {
		t.Skip("no older process outside this test's lineage")
	}
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		if r.Method == "pane.process_info" {
			return herdrtest.Reply{Result: map[string]any{"type": "pane_process_info", "process_info": map[string]any{
				"pane_id": "w14:p1", "foreground_process_group_id": stranger,
			}}}
		}
		return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
	})
	var logs bytes.Buffer
	env := map[string]string{"HERDR_SOCKET_PATH": srv.Path, "HERDR_PANE_ID": "w14:p1", "CLAUDE_PID": strconv.Itoa(stranger)}
	ctx := cli.WithLineage(reportCtx(t, srv.Path, "w14:p1", &logs), nil)
	ctx = cli.WithLookupEnv(ctx, func(k string) (string, bool) { v, ok := env[k]; return v, ok })

	_, err := runReport(ctx, statusline426)
	require.NoError(t, err)
	assert.Contains(t, logs.String(), `"reported_to":"w14:p1"`)
}

// TestReportStatuslineSwallowsHerdrErrors: a herdr failure, or a pane that
// cannot be found, is logged at debug level and nowhere else, and the command
// still exits 0.
func TestReportStatuslineSwallowsHerdrErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		handler herdrtest.Handler
		want    string
	}{
		"herdr errors": {
			handler: func(herdrtest.Request) herdrtest.Reply {
				return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "busy", Message: "try later"}}
			},
			want: "busy",
		},
		"no pane runs the process": {
			handler: func(r herdrtest.Request) herdrtest.Reply {
				if r.Method == "pane.list" {
					return herdrtest.Reply{Result: map[string]any{"type": "pane_list", "panes": []map[string]any{}}}
				}
				return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "pane_not_found", Message: "pane w1:p1 not found"}}
			},
			want: report.ErrPaneUnresolved.Error(),
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, tc.handler)
			var logs bytes.Buffer

			out, err := runReport(reportCtx(t, srv.Path, "w1:p1", &logs), statusline426)
			require.NoError(t, err)
			assert.Empty(t, out)
			assert.NotEmpty(t, srv.Requests())
			for _, r := range srv.Requests() {
				assert.NotEqual(t, "pane.report_metadata", r.Method, "nothing may be reported")
			}
			assert.Contains(t, logs.String(), tc.want)
		})
	}
}

func TestReportRejectsArguments(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{
		"positional":   {"report", "statusline", "extra"},
		"unknown flag": {"report", "statusline", "--bogus"},
		"unknown verb": {"report", "bogus"},
		"bare group":   {"report"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, func(herdrtest.Request) herdrtest.Reply {
				return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
			})
			var logs bytes.Buffer

			root := cli.Root()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetIn(strings.NewReader(statusline426))
			root.SetArgs(args)
			require.Error(t, root.ExecuteContext(reportCtx(t, srv.Path, "w1:p1", &logs)))
			assert.Empty(t, srv.Requests(), "a rejected invocation must not reach herdr")
		})
	}
}

// TestManifestMatchesTheBinary is the drift gate between herdr-plugin.toml and
// the cobra tree. `herdr plugin link` runs no build and herdr only warns about
// a bad manifest, so without this a typo ships and fails in a live herdr.
func TestManifestMatchesTheBinary(t *testing.T) {
	t.Parallel()

	m, err := plugin.LoadManifest(filepath.Join("..", "..", plugin.ManifestFile))
	require.NoError(t, err)
	require.NotEmpty(t, m.Actions, "the manifest declares no actions")

	// The Taskfile builds the same path the manifest's build step writes.
	taskfile, err := os.ReadFile(filepath.Join("..", "..", "Taskfile.yml"))
	require.NoError(t, err)
	assert.Contains(t, string(taskfile), "BINARY_DIR: bin")
	assert.Equal(t, "bin/herdr-agentisan", m.BuildOutput())
	assert.Contains(t, string(taskfile), "-o {{.BINARY_DIR}}/herdr-agentisan ./cmd/herdr-agentisan")

	// Every argv herdr runs of this binary: the actions, the startup hooks
	// and the panes that run it (btop's runs btop).
	argvs := map[string][]string{}
	for _, a := range m.Actions {
		argvs["action "+a.ID] = a.Command
	}
	require.NotEmpty(t, m.Startup, "the manifest declares no startup hook")
	for i, s := range m.Startup {
		argvs["startup "+strconv.Itoa(i)] = s.Command
	}
	for _, p := range m.Panes {
		if len(p.Command) > 0 && p.Command[0] == m.BuildOutput() {
			argvs["pane "+p.ID] = p.Command
		}
	}
	require.Contains(t, argvs, "pane "+plugin.DashboardPane, "the dashboard pane runs this binary")

	root := cli.Root()
	for name, argv := range argvs {
		t.Run(name, func(t *testing.T) {
			require.NotEmpty(t, argv)
			assert.Equal(t, m.BuildOutput(), argv[0], "herdr must run the binary the build step produces")

			cmd, rest, err := root.Find(argv[1:])
			require.NoError(t, err)
			// Find stops at the deepest match and returns the remainder, so
			// "action bogus" resolves to `action` with ["bogus"] left over.
			assert.Empty(t, rest, "argv %v does not name a command exactly", argv[1:])
			assert.NotSame(t, root, cmd, "argv %v resolves to the root", argv[1:])
			assert.True(t, cmd.Runnable(), "%q is not runnable", cmd.CommandPath())
			assert.False(t, cmd.HasSubCommands(), "%q is a group, not an action", cmd.CommandPath())
		})
	}
}

// TestManifestDeclaresTheBtopPopup: the dashboard's [ btop ] button asks
// herdr for plugin.pane.open on plugin.ID's plugin.BtopPane entrypoint. Both
// constants must name what the manifest declares, and the pane must be a
// popup running btop, or the click fails in a live herdr only.
func TestManifestDeclaresTheBtopPopup(t *testing.T) {
	t.Parallel()
	m, err := plugin.LoadManifest(filepath.Join("..", "..", plugin.ManifestFile))
	require.NoError(t, err)

	assert.Equal(t, plugin.ID, m.ID)
	var btop *plugin.Pane
	for i := range m.Panes {
		if m.Panes[i].ID == plugin.BtopPane {
			btop = &m.Panes[i]
		}
	}
	require.NotNil(t, btop, "the manifest declares no %q pane", plugin.BtopPane)
	assert.Equal(t, "popup", btop.Placement)
	assert.Equal(t, []string{"btop"}, btop.Command)
}

// TestManifestDeclaresTheDashboardSplit: herdr opens the dashboard as a split
// pane (ADR-001 D5) running `dashboard`, which reads the daemon herdr's pane
// environment names. Its entrypoint is the one the key snippet asks herdr to
// open, and its title the one team up finds it by.
func TestManifestDeclaresTheDashboardSplit(t *testing.T) {
	t.Parallel()
	m, err := plugin.LoadManifest(filepath.Join("..", "..", plugin.ManifestFile))
	require.NoError(t, err)

	var pane *plugin.Pane
	for i := range m.Panes {
		if m.Panes[i].ID == plugin.DashboardPane {
			pane = &m.Panes[i]
		}
	}
	require.NotNil(t, pane, "the manifest declares no %q pane", plugin.DashboardPane)
	assert.Equal(t, "split", pane.Placement)
	assert.Equal(t, []string{m.BuildOutput(), "dashboard"}, pane.Command, "no --fixture: it reads the daemon")
	assert.Equal(t, plugin.DashboardTitle, pane.Title, "the label herdr gives the pane, by which team up finds one prefix+d opened")
}

// TestManifestStartsTheDaemon: herdr's startup hook starts the daemon, and
// the daemon-restart action exists because linking fires no startup hook
// (ADR-001 D3).
func TestManifestStartsTheDaemon(t *testing.T) {
	t.Parallel()
	m, err := plugin.LoadManifest(filepath.Join("..", "..", plugin.ManifestFile))
	require.NoError(t, err)

	var starts bool
	for _, s := range m.Startup {
		starts = starts || slices.Equal(s.Command, []string{m.BuildOutput(), "daemon", "start"})
	}
	assert.True(t, starts, "a startup hook runs `daemon start`")

	var restart *plugin.Action
	for i := range m.Actions {
		if m.Actions[i].ID == "daemon-restart" {
			restart = &m.Actions[i]
		}
	}
	require.NotNil(t, restart, "a daemon-restart action exists")
	assert.Equal(t, []string{m.BuildOutput(), "daemon", "restart"}, restart.Command)
}
