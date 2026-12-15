package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
)

// digestText is statusSnapshot as `team digest` prints it.
const digestText = "herdr-agentisan · snapshot 2026-10-21T06:00:00Z\nPRS      ci       codex     merge\n  #886   success  approved  clean\nSEATS  none\nSLOTS  1/2 used\n"

// restSnapshot has one seat, at rest since 2000, so its idle time is
// measured from now (">99d"), never from the zero time ("–").
const restSnapshot = `{"ok":true,"data":{"v":1,"at":"2026-10-21T06:00:00Z","team":"herdr-agentisan","groups":[{"name":"coder","agents":[{"name":"ha-coder-1","pane_id":"w1:p2","status":"idle","idle_since":"2000-01-01T00:00:00Z"}]}]}}`

// restText is restSnapshot as `team digest` prints it.
const restText = "herdr-agentisan · snapshot 2026-10-21T06:00:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n  ha-coder-1      –         –  idle       >99d  –        –\nSLOTS  not reported\n"

// TestTeamDigestPrintsTextAndRefusesInJSON: `team digest` asks the daemon's
// snapshot op for --project's team, else HERDR_WORKSPACE_ID's, and prints
// the block; with --json, the op's answer. A refusal, a missing daemon or a
// stray argument is one JSON object and exit 1, as the workforce commands'.
func TestTeamDigestPrintsTextAndRefusesInJSON(t *testing.T) {
	t.Parallel()
	const noTeam = `{"ok":false,"error":{"code":"no_team","message":"workspace w9 is no team's"}}`
	tests := map[string]struct {
		args  []string
		reply string            // the daemon's answer; "" for no daemon
		env   map[string]string // more of the pane's environment
		asks  string            // the snapshot op's args; "" when the daemon is not asked
		out   string            // stdout, exactly; JSON compared as JSON
		json  bool
		code  string // the refusal's code, when out is not given
		msg   string // the start of the refusal's message, when given
	}{
		"the pane's workspace":   {args: []string{"team", "digest"}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: digestText},
		"--project":              {args: []string{"team", "digest", "--project", "herdr-agentisan"}, reply: statusSnapshot, asks: `{"project":"herdr-agentisan"}`, out: digestText},
		"--json":                 {args: []string{"team", "digest", "--json"}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: statusSnapshot, json: true},
		"refused":                {args: []string{"team", "digest"}, reply: noTeam, asks: `{"workspace_id":"w1"}`, code: "no_team"},
		"no daemon":              {args: []string{"team", "digest"}, code: "daemon_unavailable"},
		"outside herdr":          {args: []string{"team", "digest"}, env: map[string]string{"HERDR_SOCKET_PATH": ""}, code: "daemon_unavailable"},
		"a broken environment":   {args: []string{"team", "digest"}, env: map[string]string{"HERDR_PLUGIN_CONTEXT_JSON": "{"}, code: "daemon_unavailable"},
		"an unreadable snapshot": {args: []string{"team", "digest"}, reply: `{"ok":true,"data":{"v":2}}`, asks: `{"workspace_id":"w1"}`, code: "failed", msg: "daemon protocol violation: snapshot: "},
		"a seat at rest":         {args: []string{"team", "digest"}, reply: restSnapshot, asks: `{"workspace_id":"w1"}`, out: restText},
		"an argument":            {args: []string{"team", "digest", "w1"}, code: "bad_request"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, pane := paneShell(t, paneHerdr("w14:p1"), false)
			lookup := func(k string) (string, bool) {
				if v, ok := tc.env[k]; ok {
					return v, v != ""
				}
				if k == "HERDR_WORKSPACE_ID" {
					return "w1", true
				}
				return pane(k)
			}
			var asked <-chan string
			if tc.reply != "" {
				asked = fakeDaemon(t, e, tc.reply)
			}
			stdout, _, err := runOutCtx(t, cli.WithDaemonHooks(t.Context(), refuseSpawn(t)), lookup, tc.args...)
			if tc.code != "" {
				require.Error(t, err)
				assert.Equal(t, 1, cli.ExitCode(err))
			} else {
				require.NoError(t, err)
			}
			switch {
			case tc.json:
				assert.JSONEq(t, tc.out, stdout)
			case tc.out != "":
				assert.Equal(t, tc.out, stdout)
			default:
				var refusal struct {
					OK    bool `json:"ok"`
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				require.NoError(t, json.Unmarshal([]byte(stdout), &refusal), "one JSON object: %q", stdout)
				assert.False(t, refusal.OK)
				assert.Equal(t, tc.code, refusal.Error.Code)
				if tc.msg != "" {
					assert.True(t, strings.HasPrefix(refusal.Error.Message, tc.msg), "message %q", refusal.Error.Message)
				}
			}
			if tc.asks != "" {
				var req struct {
					Op   string          `json:"op"`
					Args json.RawMessage `json:"args"`
				}
				require.NoError(t, json.Unmarshal([]byte(received(t, asked)), &req))
				assert.Equal(t, "snapshot", req.Op)
				assert.JSONEq(t, tc.asks, string(req.Args))
			}
		})
	}
}

// TestTeamDigestWaitsOutNotReady: before the daemon's first poll the
// snapshot op answers not_ready (A18); team digest asks again, as the
// workforce commands do (A52), and prints the block once it answers.
func TestTeamDigestWaitsOutNotReady(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asks := notReadyThen(t, e, 2, statusSnapshot)
	out, _, err := runOut(t, e.lookup(map[string]string{}), "team", "digest", "--project", "herdr-agentisan")
	require.NoError(t, err)
	assert.Equal(t, digestText, out)
	assert.Equal(t, int32(3), asks.Load())
}
