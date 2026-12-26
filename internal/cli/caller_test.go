package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestACallerOnTheSharedAppServer (A64, NERD-5506): under Codex's shared
// app-server the command's HERDR_PANE_ID and HERDR_AGENTISAN_WORKER are the
// session's that started the daemon, w14:p1's ha-coder-1, and its lineage runs
// through w14:p1's shell (codexLineage(true)); once that TUI exits, it runs
// to init and confirms no pane (appServerAlone), and main sent as ha-coder-1.
// So send, handoff ready and handoff ack with no target refuse caller_unverified in
// one JSON object, exit 1, and the daemon is never asked; team status asks
// with no caller pane, so it takes its fallbacks. From the pane's own Codex
// (--no-daemon) each asks as before.
func TestACallerOnTheSharedAppServer(t *testing.T) {
	t.Parallel()
	const ok = `{"ok":true,"data":{}}`
	env := map[string]string{"HERDR_PANE_ID": "w14:p1", "HERDR_AGENTISAN_WORKER": "ha-coder-1", "CODEX_THREAD_ID": "019a"}
	shared, own := codexLineage(true), codexLineage(false)
	tests := map[string]struct {
		args        []string
		lineage     func() *report.Lineage
		sent        string // "" when the daemon is never asked
		workerReads int32
	}{
		"send":                                 {args: []string{"send", "boss", "hi"}, lineage: shared},
		"worker ctx":                           {args: []string{"worker", "ctx"}, lineage: shared},
		"worker ctx, its own":                  {args: []string{"worker", "ctx"}, lineage: own, sent: `{"v":1,"op":"worker.ctx","args":{"caller_pane":"w14:p1"}}`},
		"handoff ack":                          {args: []string{"handoff", "ack"}, lineage: shared},
		"handoff ready":                        {args: []string{"handoff", "ready"}, lineage: shared},
		"send, the starting TUI gone":          {args: []string{"send", "boss", "hi"}, lineage: appServerAlone},
		"handoff ready, the starting TUI gone": {args: []string{"handoff", "ready"}, lineage: appServerAlone},
		"handoff ack, the starting TUI gone":   {args: []string{"handoff", "ack"}, lineage: appServerAlone},
		"handoff ack, its own":                 {args: []string{"handoff", "ack"}, lineage: own, sent: `{"v":1,"op":"handoff.ack","args":{"caller_pane":"w14:p1"}}`},
		"team check":                           {args: []string{"team", "check", "--project", "ha"}, lineage: shared, sent: `{"v":1,"op":"team.check","args":{"project":"ha"}}`},
		"team status":                          {args: []string{"team", "status"}, lineage: shared, sent: `{"v":1,"op":"team.status","args":{}}`},
		"send, the pane's own Codex":           {args: []string{"send", "boss", "hi"}, lineage: own, workerReads: 1, sent: `{"v":1,"op":"send","args":{"to":"boss","body":"hi","caller_pane":"w14:p1","worker":"ha-coder-1"}}`},
		"handoff ready, its own":               {args: []string{"handoff", "ready"}, lineage: own, workerReads: 1, sent: `{"v":1,"op":"handoff.ready","args":{"caller_pane":"w14:p1","worker":"ha-coder-1"}}`},
		"team status, its own Codex":           {args: []string{"team", "status"}, lineage: own, sent: `{"v":1,"op":"team.status","args":{"caller_pane":"w14:p1"}}`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
			sent := fakeDaemon(t, e, ok)
			root := cli.Root()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(io.Discard)
			root.SetArgs(tc.args)
			var workerReads atomic.Int32
			baseLookup := e.lookup(env)
			lookup := func(k string) (string, bool) {
				if k == workforce.WorkerEnv {
					workerReads.Add(1)
				}
				return baseLookup(k)
			}
			err := root.ExecuteContext(cli.WithLookupEnv(cli.WithLineage(t.Context(), tc.lineage), lookup))
			got := oneJSONObject(t, out.String())
			assert.Equal(t, tc.workerReads, workerReads.Load(), "only a verified caller reads its worker")
			if tc.sent == "" {
				require.Error(t, err, "a refusal exits 1")
				var refusal struct {
					Error struct{ Code, Message string } `json:"error"`
				}
				require.NoError(t, json.Unmarshal(out.Bytes(), &refusal))
				assert.Equal(t, "caller_unverified", refusal.Error.Code)
				assert.Contains(t, refusal.Error.Message, "--no-daemon")
				assert.Empty(t, sent, "the daemon is never asked")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, true, got["ok"])
			require.Len(t, sent, 1)
			assert.JSONEq(t, tc.sent, <-sent)
		})
	}
}

// TestACallerInTheSandboxNamespace (A64, A25): send, handoff ready and ack with
// no target, in Codex's network sandbox whose pid namespace hides Codex from
// their walk, get A25's answer before any dial: daemon_unavailable, the
// sandbox as the cause and the boss as who to ask, ending with the gate's
// cause, never the advice to start Codex with --no-daemon; the daemon is
// never asked. A team op takes its fallbacks. The sandbox's variable alone
// never makes it so: the shared app-server with it, and no Codex in a walk
// without it, are still caller_unverified.
func TestACallerInTheSandboxNamespace(t *testing.T) {
	t.Parallel()
	const ok = `{"ok":true,"data":{}}`
	outside := map[string]string{"HERDR_PANE_ID": "w14:p1", "HERDR_AGENTISAN_WORKER": "ha-coder-1", "CODEX_THREAD_ID": "019a"}
	inside := maps.Clone(outside)
	inside["CODEX_SANDBOX_NETWORK_DISABLED"] = "1"
	const (
		caller  = "the caller runs under Codex but not in its pane's own codex: "
		missing = ": cannot verify which process hosts the codex session: no lineage with a cmdline reader"
		hidden  = "no codex process among the reporting process's ancestors: lineage [4999]"
	)
	empty := func() *report.Lineage { return &report.Lineage{} }
	tests := map[string]struct {
		args    []string
		env     map[string]string
		lineage func() *report.Lineage
		code    string // "" when the daemon is asked
		sent    string
		want    string
	}{
		"send":                        {args: []string{"send", "boss", "hi"}, env: inside, lineage: sandboxNamespace, code: "daemon_unavailable"},
		"worker ctx":                  {args: []string{"worker", "ctx"}, env: inside, lineage: sandboxNamespace, code: "daemon_unavailable", want: sandboxedPrefix + ctxHint + ": " + caller + hidden},
		"worker ctx, empty":           {args: []string{"worker", "ctx"}, env: inside, lineage: empty, code: "caller_unverified", want: caller + ctxHint + missing},
		"worker ctx, outside":         {args: []string{"worker", "ctx"}, env: outside, lineage: empty, code: "caller_unverified", want: caller + "start Codex with --no-daemon, and run the command outside its sandbox" + missing},
		"worker ctx, approved":        {args: []string{"worker", "ctx"}, env: inside, lineage: codexLineage(false), sent: `{"v":1,"op":"worker.ctx","args":{"caller_pane":"w14:p1"}}`},
		"handoff ack":                 {args: []string{"handoff", "ack"}, env: inside, lineage: sandboxNamespace, code: "daemon_unavailable"},
		"handoff ack, shared server":  {args: []string{"handoff", "ack"}, env: inside, lineage: codexLineage(true), code: "caller_unverified"},
		"handoff ack, outside":        {args: []string{"handoff", "ack"}, env: outside, lineage: sandboxNamespace, code: "caller_unverified"},
		"handoff ready":               {args: []string{"handoff", "ready"}, env: inside, lineage: sandboxNamespace, code: "daemon_unavailable"},
		"team status":                 {args: []string{"team", "status"}, env: inside, lineage: sandboxNamespace, sent: `{"v":1,"op":"team.status","args":{}}`},
		"send, the shared app-server": {args: []string{"send", "boss", "hi"}, env: inside, lineage: codexLineage(true), code: "caller_unverified"},
		"send, outside the sandbox":   {args: []string{"send", "boss", "hi"}, env: outside, lineage: sandboxNamespace, code: "caller_unverified"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
			sent := fakeDaemon(t, e, ok)
			root := cli.Root()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(io.Discard)
			root.SetArgs(tc.args)
			var workerReads atomic.Int32
			baseLookup := e.lookup(tc.env)
			lookup := func(k string) (string, bool) {
				if k == workforce.WorkerEnv {
					workerReads.Add(1)
				}
				return baseLookup(k)
			}
			err := root.ExecuteContext(cli.WithLookupEnv(cli.WithLineage(t.Context(), tc.lineage), lookup))
			got := oneJSONObject(t, out.String())
			assert.Zero(t, workerReads.Load(), "an unverified caller never reads the inherited worker")
			if tc.code == "" {
				require.NoError(t, err)
				assert.Equal(t, true, got["ok"])
				require.Len(t, sent, 1)
				assert.JSONEq(t, tc.sent, <-sent)
				return
			}
			require.Error(t, err, "a refusal exits 1")
			var refusal struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &refusal))
			assert.Equal(t, tc.code, refusal.Error.Code)
			assert.Empty(t, sent, "the daemon is never asked")
			msg := refusal.Error.Message
			assert.Equal(t, 1, cli.ExitCode(err))
			if tc.want != "" {
				assert.Equal(t, tc.want, msg)
				return
			}
			if tc.code == "caller_unverified" {
				assert.Contains(t, msg, "--no-daemon")
				return
			}
			assert.Equal(t, sandboxedPrefix+delegateHint+": "+caller+hidden, msg)
			assert.NotContains(t, msg, "--no-daemon")
			assert.NotContains(t, msg, "dial unix", "nothing was dialed")
		})
	}
}

// sandboxNamespace is a command's lineage in Codex's network sandbox, whose
// pid namespace starts at the shell Codex runs it through: the command (5000)
// -> bash (4999), the namespace's first process. No Codex is in it.
func sandboxNamespace() *report.Lineage {
	procs := map[int]report.Stat{5000: {PPID: 4999, Start: 90}, 4999: {PPID: 1, Start: 80}}
	argv := map[int][]string{5000: {"herdr-agentisan", "send", "boss", "hi"}, 4999: {"/bin/bash", "-lc", "herdr-agentisan send boss hi"}}
	return report.ReadLineage(5000, func(pid int) (report.Stat, error) {
		s, ok := procs[pid]
		if !ok {
			return report.Stat{}, errors.New("no such process")
		}
		return s, nil
	}).WithCmdline(func(pid int) ([]string, error) { return argv[pid], nil })
}

// appServerAlone is the shared app-server's lineage once the TUI that started
// it has exited: the command (5000) -> the app-server (4999) -> init. No
// process in it is w14:p1's shell, so no pane is confirmed (A22).
func appServerAlone() *report.Lineage {
	procs := map[int]report.Stat{5000: {PPID: 4999, Start: 90}, 4999: {PPID: 1, Start: 80}}
	argv := map[int][]string{5000: {"herdr-agentisan", "send", "boss", "hi"}, 4999: {"codex", "app-server", "--listen", "unix://"}}
	return report.ReadLineage(5000, func(pid int) (report.Stat, error) {
		s, ok := procs[pid]
		if !ok {
			return report.Stat{}, errors.New("no such process")
		}
		return s, nil
	}).WithCmdline(func(pid int) ([]string, error) { return argv[pid], nil })
}
