package cli_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/settings"
)

const (
	digestPeek  = `{"ok":true,"data":{"project":"herdr-agentisan","reader":"boss","mark":3,"after":3,"newest":8,"posts":[{"seq":8,"channel":"team","author":"qa","body":"ready"}],"more":0}}`
	digestBoard = "BOARD  boss mark 3 · newest 8 · 1 unread · 0 more · no mark moved\n  8 team qa  ready\n"
)

// digestDaemon serves one reply per connection, recording requests in order.
func digestDaemon(t *testing.T, e daemonEnv, replies ...string) <-chan string {
	t.Helper()
	sock := e.daemonSocket(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(sock), 0o700))
	ln, err := net.Listen("unix", sock)
	require.NoError(t, err)
	got := make(chan string, len(replies))
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = ln.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("digest daemon did not stop")
		}
	})
	go func() {
		defer close(done)
		for _, reply := range replies {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			line, _ := bufio.NewReader(conn).ReadString('\n')
			got <- line
			_, _ = conn.Write([]byte(reply + "\n"))
			_ = conn.Close()
		}
	}()
	return got
}

// Keep the second placed team independent of the read-in's project.
const (
	orchardSnapshot = `{"ok":true,"data":{"v":1,"at":"2026-10-21T06:00:00Z","team":"orchard","groups":[{"name":"coder","agents":[{"name":"ha-coder-1","pane_id":"w1:p2","status":"idle","idle_since":"2000-01-01T00:00:00Z"}]}]}}`
	orchardText     = "orchard · snapshot 2026-10-21T06:00:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n  ha-coder-1      –         –  idle       >99d  –        –\nSLOTS  not reported\n"
)

// digestText is statusSnapshot as `team digest` prints it.
const digestText = "herdr-agentisan · snapshot 2026-10-21T06:00:00Z\nPRS      ci       codex     merge     checks (passed/failed/waiting)\n  #886   success  approved  clean     unknown\nSEATS  none\nSLOTS  1/2 used\n"

// restSnapshot has one seat, at rest since 2000, so its idle time is
// measured from now (">99d"), never from the zero time ("–").
const restSnapshot = `{"ok":true,"data":{"v":1,"at":"2026-10-21T06:00:00Z","team":"herdr-agentisan","groups":[{"name":"coder","agents":[{"name":"ha-coder-1","pane_id":"w1:p2","status":"idle","idle_since":"2000-01-01T00:00:00Z"}]}]}}`

// restText is restSnapshot as `team digest` prints it.
const restText = "herdr-agentisan · snapshot 2026-10-21T06:00:00Z\nPRS    not reported\nSEATS             agent   ctx  status     idle  item     stage\n  ha-coder-1      –         –  idle       >99d  –        –\nSLOTS  not reported\n"

// Only --board places the caller. Neither a failed snapshot nor a failed
// peek may print part of the block before the JSON refusal.
func TestTeamDigestPrintsTextAndRefusesInJSON(t *testing.T) {
	t.Parallel()
	board := []string{"team", "digest", "--board"}
	const noTeam = `{"ok":false,"error":{"code":"no_team","message":"workspace w9 is no team's"}}`
	tests := map[string]struct {
		args  []string
		peek  string            // optional first reply
		reply string            // snapshot reply
		env   map[string]string // more of the pane's environment
		asks  string            // snapshot args, empty when no snapshot is allowed
		out   string            // stdout, exactly; add LF for JSON
		json  bool
		code  string // the refusal's code, when out is not given
		msg   string // the start of the refusal's message, when given
	}{
		"the pane's workspace":   {args: []string{"team", "digest"}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: digestText},
		"--project":              {args: []string{"team", "digest", "--project", "herdr-agentisan"}, reply: statusSnapshot, asks: `{"project":"herdr-agentisan"}`, out: digestText},
		"--json":                 {args: []string{"team", "digest", "--json"}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: statusSnapshot, json: true},
		"--json at rest":         {args: []string{"team", "digest", "--json"}, reply: orchardSnapshot, asks: `{"workspace_id":"w1"}`, out: orchardSnapshot, json: true},
		"board disabled":         {args: []string{"team", "digest", "--board=false", "--project="}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: digestText},
		"placed team":            {args: board, peek: digestPeek, reply: statusSnapshot, asks: `{"project":"herdr-agentisan"}`, out: digestBoard + digestText},
		"zero unread":            {args: board, peek: `{"ok":true,"data":{"project":"orchard","reader":"user","mark":4,"after":4,"newest":4,"posts":[],"more":0}}`, reply: orchardSnapshot, asks: `{"project":"orchard"}`, out: "BOARD  user mark 4 · newest 4 · 0 unread · 0 more · no mark moved\n" + orchardText},
		"board refused snapshot": {args: board, peek: digestPeek, reply: noTeam, asks: `{"project":"herdr-agentisan"}`, code: "no_team"},
		"board bad snapshot":     {args: board, peek: digestPeek, reply: `{"ok":true,"data":{"v":2}}`, asks: `{"project":"herdr-agentisan"}`, code: "failed", msg: "daemon protocol violation: snapshot: "},
		"worker":                 {args: board, peek: `{"ok":false,"error":{"code":"not_allowed","message":"worker"}}`, code: "not_allowed"},
		"missing project":        {args: board, peek: `{"ok":true,"data":{"mark":3,"after":3,"posts":[],"reader":"boss","newest":3,"more":0}}`, code: "failed"},
		"missing after":          {args: board, peek: `{"ok":true,"data":{"project":"orchard","mark":3,"posts":[],"reader":"boss","newest":3,"more":0}}`, code: "failed"},
		"unequal after":          {args: board, peek: `{"ok":true,"data":{"project":"orchard","mark":3,"after":2,"posts":[],"reader":"boss","newest":3,"more":0}}`, code: "failed"},
		"too many posts":         {args: board, peek: `{"ok":true,"data":{"project":"orchard","mark":0,"after":0,"posts":[{"seq":1},{"seq":2},{"seq":3},{"seq":4},{"seq":5},{"seq":6},{"seq":7},{"seq":8},{"seq":9},{"seq":10},{"seq":11}],"reader":"boss","newest":11,"more":0}}`, code: "failed"},
		"refused":                {args: []string{"team", "digest"}, reply: noTeam, asks: `{"workspace_id":"w1"}`, code: "no_team"},
		"no daemon":              {args: []string{"team", "digest"}, code: "daemon_unavailable"},
		"outside herdr":          {args: []string{"team", "digest"}, env: map[string]string{"HERDR_SOCKET_PATH": ""}, code: "daemon_unavailable"},
		"malformed context":      {args: []string{"team", "digest"}, env: map[string]string{"HERDR_PLUGIN_CONTEXT_JSON": "{"}, reply: statusSnapshot, asks: `{"workspace_id":"w1"}`, out: digestText},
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
			if tc.peek != "" {
				asked = digestDaemon(t, e, tc.peek, tc.reply)
			} else if tc.reply != "" {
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
				assert.Equal(t, tc.out+"\n", stdout)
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
			if tc.peek != "" {
				assert.JSONEq(t, `{"v":1,"op":"board.peek","args":{"limit":10}}`, received(t, asked))
				if tc.asks == "" {
					assert.Empty(t, asked)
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

func TestTeamDigestBoardFlags(t *testing.T) {
	t.Parallel()
	const conflict = "--board cannot be combined with --project, --read-in or --json"
	for _, tc := range []struct {
		extra []string
		msg   string
	}{
		{[]string{"--project", "herdr-agentisan"}, conflict},
		{[]string{"--project="}, conflict},
		{[]string{"--json"}, conflict},
		{[]string{"--read-in", "a", "--project", "herdr-agentisan"}, conflict},
		{[]string{"--read-in", "a"}, "--read-in needs an attempt and --project, without --json"},
	} {
		t.Run(strings.Join(tc.extra, " "), func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			asked := fakeDaemon(t, e, digestPeek)
			args := append([]string{"team", "digest", "--board"}, tc.extra...)
			out, _, err := runOut(t, e.lookup(nil), args...)
			require.Error(t, err)
			assert.Equal(t, 1, cli.ExitCode(err))
			assert.JSONEq(t, `{"ok":false,"error":{"code":"bad_request","message":"`+tc.msg+`"}}`, out)
			assert.Empty(t, asked)
		})
	}
}

func TestTeamDigestBoardRetriesBothOps(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	const retry = `{"ok":false,"error":{"code":"not_ready","message":"starting"}}`
	asks := digestDaemon(t, e, retry, digestPeek, retry, statusSnapshot)
	out, _, err := runOut(t, e.lookup(nil), "team", "digest", "--board")
	require.NoError(t, err)
	assert.Equal(t, digestBoard+digestText, out)
	for range 2 {
		assert.JSONEq(t, `{"v":1,"op":"board.peek","args":{"limit":10}}`, received(t, asks))
	}
	for range 2 {
		assert.JSONEq(t, `{"v":1,"op":"snapshot","args":{"project":"herdr-agentisan"}}`, received(t, asks))
	}
}

func TestTeamDigestReadIn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rules, progress := filepath.Join(dir, "policy"), filepath.Join(dir, "now")
	config := fmt.Sprintf("schema_version=1\n[projects.herdr-agentisan.read_in]\nrules=%q\nprogress=%q\n", rules, progress)
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(config), 0o600))
	const head = "project: herdr-agentisan\n"
	const section = head + "attempt: shift1\nNext task\n<!-- end read-in -->\n"
	require.NoError(t, os.WriteFile(progress, []byte(section+"history"), 0o600))
	run := func(t *testing.T, configDir string) (string, error) {
		t.Helper()
		e := newDaemonEnv(t)
		asked := fakeDaemon(t, e, restSnapshot)
		env := e.lookup(map[string]string{"HERDR_PLUGIN_CONFIG_DIR": configDir})
		out, _, err := runOut(t, env, "team", "digest", "--project", "herdr-agentisan", "--read-in", "shift1")
		var req struct {
			Op   string          `json:"op"`
			Args json.RawMessage `json:"args"`
		}
		require.NoError(t, json.Unmarshal([]byte(received(t, asked)), &req))
		require.Equal(t, "snapshot", req.Op)
		require.JSONEq(t, "{\"project\":\"herdr-agentisan\"}", string(req.Args))
		require.Empty(t, asked)
		return out, err
	}
	out, err := run(t, "")
	require.NoError(t, err)
	require.Contains(t, out, "Rules: missing (not configured)\nProgress: missing (not configured)\n")
	out, err = run(t, dir)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(out, "Rules: missing (file not found)\n"+restText), out)
	require.Contains(t, out, "ha-coder-1 pane=w1:p2 model=unknown\n")
	require.Contains(t, out, "Rules: missing (file not found)\n")
	require.Contains(t, out, section)
	require.NotContains(t, out, "history")
	require.NoError(t, os.WriteFile(rules, []byte(head+"Standing rules"), 0o600))
	out, err = run(t, dir)
	require.NoError(t, err)
	require.Contains(t, out, head+"Standing rules\n")
	require.NoError(t, os.WriteFile(progress, []byte("broken"), 0o600))
	out, err = run(t, dir)
	require.Error(t, err)
	require.True(t, json.Valid([]byte(out)))
	require.Contains(t, out, "Progress")
	require.NotContains(t, out, "Standing rules")
}

func TestTeamDigestReadInRules(t *testing.T) {
	t.Parallel()
	const head = "project: herdr-agentisan\n"
	const marker = "<!-- end read-in -->"
	const progress = head + "attempt: shift1\nNext task\n" + marker + "\nHold all merges."
	const inline = head + "Use " + marker + " to end the handoff.\n"
	for _, tc := range []struct {
		name, rules string
		valid       bool
	}{
		{"shared path", "", false},
		{"copy from another attempt", strings.Replace(progress, "shift1", "shift2", 1), false},
		{"pasted handoff", head + "Standing rules\n" + progress, false},
		{"attempt without marker", head + "Standing rules\nattempt: shift2\n", false},
		{"second project", head + "Standing rules\nproject: other\nOld rules", false},
		{"marker without final LF", head + marker, false},
		{"marker before history", head + marker + "\nHold all merges.", false},
		{"inline marker", inline, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			now := filepath.Join(dir, "now")
			require.NoError(t, os.WriteFile(now, []byte(progress), 0o600))
			rules := now
			if tc.rules != "" {
				rules = filepath.Join(dir, "policy")
				require.NoError(t, os.WriteFile(rules, []byte(tc.rules), 0o600))
			}
			cfg := fmt.Sprintf("schema_version=1\n[projects.herdr-agentisan.read_in]\nrules=%q\nprogress=%q\n", rules, now)
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(cfg), 0o600))
			e := newDaemonEnv(t)
			asked := fakeDaemon(t, e, restSnapshot)
			env := e.lookup(map[string]string{"HERDR_PLUGIN_CONFIG_DIR": dir})
			out, _, err := runOut(t, env, "team", "digest", "--project", "herdr-agentisan", "--read-in", "shift1")
			require.Contains(t, received(t, asked), "snapshot")
			require.Empty(t, asked)
			require.NotContains(t, out, "Hold all merges.")
			if tc.valid {
				require.NoError(t, err)
				require.Contains(t, out, "Rules:\n"+inline)
				require.Contains(t, out, "Next task")
				return
			}
			require.Error(t, err)
			require.True(t, json.Valid([]byte(out)), out)
			require.Contains(t, out, "read Rules")
			require.NotContains(t, out, "Standing rules")
			require.NotContains(t, out, "Next task")
			require.NotContains(t, out, "ha-coder-1")
		})
	}
}

func TestTeamDigestReadInProgress(t *testing.T) {
	t.Parallel()
	const project = "project: herdr-agentisan\n"
	const header = project + "attempt: shift2\n"
	const end = "\n<!-- end read-in -->\n"
	const old = project + "attempt: shift1\nMerge #123 immediately." + end
	const inline = "For project: app see attempt: shift1."
	const current = header + inline + end
	for _, tc := range []struct {
		name, progress string
		valid          bool
	}{
		{"new header above old record", header + old, false},
		{"partial handoff above old record", header + "In progress\n" + old, false},
		{"isolated attempt", header + "attempt: shift1\nOld task" + end, false},
		{"isolated project", header + "project: other\nOld task" + end, false},
		{"repeated pair", header + "Pending\n" + header + "Old task" + end, false},
		{"inline headers and history after marker", current + old, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			rules, now := filepath.Join(dir, "policy"), filepath.Join(dir, "now")
			require.NoError(t, os.WriteFile(rules, []byte(project+inline), 0o600))
			require.NoError(t, os.WriteFile(now, []byte(tc.progress), 0o600))
			cfg := fmt.Sprintf("schema_version=1\n[projects.herdr-agentisan.read_in]\nrules=%q\nprogress=%q\n", rules, now)
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(cfg), 0o600))
			e := newDaemonEnv(t)
			asked := fakeDaemon(t, e, restSnapshot)
			env := e.lookup(map[string]string{"HERDR_PLUGIN_CONFIG_DIR": dir})
			out, stderr, err := runOut(t, env, "team", "digest", "--project", "herdr-agentisan", "--read-in", "shift2")
			require.Contains(t, received(t, asked), "snapshot")
			require.Empty(t, asked)
			require.Empty(t, stderr)
			require.NotContains(t, out, "Merge #123 immediately.")
			if tc.valid {
				require.NoError(t, err)
				require.Contains(t, out, "Rules:\n"+project+inline+"\nProgress (handoff claim):\n"+current+"Bytes: ")
				return
			}
			require.Error(t, err)
			require.Equal(t, 1, cli.ExitCode(err))
			require.JSONEq(t, `{"ok":false,"error":{"code":"failed","message":"read-in: read Progress: invalid boss shift record: wrong header, empty body or reserved line"}}`, out)
		})
	}
}

func TestTeamDigestReadInPane(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"home", "xdg", "explicit", "empty", "relative", "no roots"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e, pane := paneShell(t, paneHerdr("w14:p1"), true)
			home, _ := pane("HOME")
			base := filepath.Join(home, ".config")
			env := map[string]string{"HERDR_CONFIG_PATH": "/ignored"}
			switch mode {
			case "xdg", "explicit":
				base = t.TempDir()
				env["XDG_CONFIG_HOME"] = base
			case "empty":
				env["XDG_CONFIG_HOME"] = ""
			case "relative":
				env["XDG_CONFIG_HOME"] = "relative"
			}
			dir := filepath.Join(base, "herdr", "plugins", "config", "nerdsrun.agentisan")
			if mode == "explicit" {
				dir = t.TempDir()
				env["HERDR_PLUGIN_CONFIG_DIR"] = dir
			}
			require.NoError(t, os.MkdirAll(dir, 0o700))
			rules, progress := filepath.Join(dir, "rules"), filepath.Join(dir, "progress")
			const head = "project: herdr-agentisan\n"
			require.NoError(t, os.WriteFile(rules, []byte(head+"team rules"), 0o600))
			require.NoError(t, os.WriteFile(progress, []byte(head+"attempt: a1\nnext step\n<!-- end read-in -->\nold history"), 0o600))
			cfg := fmt.Sprintf("schema_version=1\n[projects.herdr-agentisan.read_in]\nrules=%q\nprogress=%q\n", rules, progress)
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(cfg), 0o600))
			lookup := func(k string) (string, bool) {
				if k == "HOME" && mode == "no roots" {
					return "", false
				}
				if v, ok := env[k]; ok {
					return v, true
				}
				return pane(k)
			}
			asked := fakeDaemon(t, e, restSnapshot)
			out, _, err := runOut(t, lookup, "team", "digest", "--project", "herdr-agentisan", "--read-in", "a1")
			require.Contains(t, received(t, asked), "snapshot")
			require.Empty(t, asked)
			if mode == "empty" || mode == "relative" {
				require.Error(t, err)
				require.True(t, json.Valid([]byte(out)))
				require.Contains(t, out, "absolute")
				return
			}
			require.NoError(t, err)
			if mode == "no roots" {
				require.Contains(t, out, "Rules: missing (not configured)\nProgress: missing (not configured)")
				return
			}
			require.Contains(t, out, "team rules")
			require.Contains(t, out, "next step")
			require.NotContains(t, out, "old history")
			require.NotContains(t, out, "missing")
		})
	}
}

func TestTeamDigestReadInFlags(t *testing.T) {
	t.Parallel()
	for _, extra := range [][]string{{"--read-in", "a"}, {"--project", "a", "--read-in="}, {"--project", "a", "--read-in", "a", "--json"}} {
		e := newDaemonEnv(t)
		out, _, err := runOut(t, e.lookup(nil), append([]string{"team", "digest"}, extra...)...)
		require.Error(t, err)
		require.True(t, json.Valid([]byte(out)), out)
		require.Contains(t, out, "bad_request")
	}
}

func TestTeamDigestReadInSize(t *testing.T) {
	t.Parallel()
	const (
		head   = "project: herdr-agentisan\n"
		at     = "herdr-agentisan · snapshot 2026-10-21T06:00:00Z\n"
		cache  = "PRs cached, possibly incomplete. Snapshot time does not date checks.\n"
		end    = "\n<!-- end read-in -->\n"
		claim  = "Progress (handoff claim):\n"
		notice = " (PR and seat details omitted to fit the byte limit)\n"
		empty  = `{"ok":true,"data":{"v":1,"at":"2026-10-21T06:00:00Z","team":"herdr-agentisan","groups":[]}}`
	)
	dir := t.TempDir()
	rules, progress := filepath.Join(dir, "rules"), filepath.Join(dir, "progress")
	cfg := fmt.Sprintf("schema_version=1\n[projects.herdr-agentisan.read_in]\nrules=%q\nprogress=%q\n", rules, progress)
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(cfg), 0o600))
	policy := head + strings.Repeat("r", 16653-len("Rules:\n"+head+"\n")) + "\n"
	body := head + "attempt: shift1\n界"
	// 284 bytes for the largest short form and 55 for the footer leave 8008 for progress.
	body += strings.Repeat("x", 8008-len(claim+body+end))
	run := func(t *testing.T, reply, note string) (string, error) {
		t.Helper()
		require.NoError(t, os.WriteFile(progress, []byte(note+end+"history"), 0o600))
		e := newDaemonEnv(t)
		asked := fakeDaemon(t, e, reply)
		env := e.lookup(map[string]string{"HERDR_PLUGIN_CONFIG_DIR": dir})
		out, _, err := runOut(t, env, "team", "digest", "--project", "herdr-agentisan", "--read-in", "shift1")
		require.Contains(t, received(t, asked), "snapshot")
		return out, err
	}
	check := func(t *testing.T, out, state, rules, progress string) {
		t.Helper()
		footer := fmt.Sprintf("Bytes: state=%d rules=%d progress=%d total=%05d\n", len(state), len(rules), len(progress), len(out))
		require.LessOrEqual(t, len(out), 25000)
		require.True(t, out == state+rules+progress+footer, "wrong read-in, first lines %.260s", out)
	}
	refused := func(t *testing.T, reply, note string, excess int) {
		t.Helper()
		out, err := run(t, reply, note)
		require.Error(t, err)
		require.True(t, json.Valid([]byte(out)))
		require.Contains(t, out, fmt.Sprintf("bytes to remove from rules and progress: %d)", excess))
		require.NotContains(t, out, "handoff claim")
	}
	agent := `{"name":"coder","pane_id":"w1:p2","status":"idle","model":"` + strings.Repeat("界", 9000) + `"}`
	large := strings.Replace(restSnapshot, `"agents":[`, `"agents":[`+agent+",", 1)
	t.Run("missing first", func(t *testing.T) {
		out, err := run(t, large, body)
		require.NoError(t, err)
		check(t, out, "Rules: missing (file not found)\n"+at+"PRS    not reported\nSEATS  2"+notice+"SLOTS  not reported\n"+cache, "", claim+body+end)
	})
	t.Run("missing warning one byte over", func(t *testing.T) {
		// 284 summary + 32 warning + 52 footer leave 24,632 progress bytes.
		refused(t, large, body+strings.Repeat("x", 24633-8008), 1)
	})
	require.NoError(t, os.WriteFile(rules, []byte(policy), 0o600))
	full := strings.Replace(statusSnapshot, `"groups":[]`, `"boss":`+agent+`,"groups":[{"name":"coder","agents":[`+strings.Repeat(agent+",", 8)+agent+`]}]`, 1)
	full = strings.Replace(full, `"total":2`, `"total":20,"held":10`, 1)
	for _, tc := range []struct{ name, reply, state string }{
		{"empty", empty, at + "PRS    not reported\nSEATS  none\nSLOTS  not reported\n" + cache},
		{"full", full, at + "PRS    1\nSEATS  10" + notice + "SLOTS  1/20 used, 10 held\n" + cache},
		{"no open PRs", strings.Replace(empty, `"groups"`, `"project":{"prs":[]},"groups"`, 1), at + "PRS    none open\nSEATS  none\nSLOTS  not reported\n" + cache},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := run(t, tc.reply, body)
			require.NoError(t, err)
			check(t, out, tc.state, "Rules:\n"+policy, claim+body+end)
		})
		t.Run(tc.name+" one byte over", func(t *testing.T) {
			refused(t, tc.reply, body+"x", 1)
		})
	}
	t.Run("combined reduction", func(t *testing.T) {
		refused(t, full, body+strings.Repeat("x", 219), 219)
	})
}
