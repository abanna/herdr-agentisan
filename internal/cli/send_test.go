package cli_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// runStdin is runOut with stdin.
func runStdin(t *testing.T, lookup func(string) (string, bool), stdin string, args ...string) (stdout string, err error) {
	t.Helper()
	root := cli.Root()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err = root.ExecuteContext(cli.WithLookupEnv(cli.WithLineage(t.Context(), testLineage), lookup))
	return out.String(), err
}

// TestSendAsksTheDaemon: send sends its op with the recipient, the body,
// from its argument or, for -, stdin byte for byte, the caller's pane as
// workforce.FindCallerPane confirms it, and HERDR_AGENTISAN_WORKER; and
// prints the daemon's answer as the envelope.
func TestSendAsksTheDaemon(t *testing.T) {
	t.Parallel()
	const ok = `{"ok":true,"data":{"id":"01J","state":"queued","to":{"kind":"boss","id":"ha-boss"},"from":{"kind":"worker","id":"ha-coder-1"}}}`
	const unknown = `{"ok":false,"error":{"code":"unknown_recipient","message":"no live worker has the id \"ha-coder-9\""}}`
	atTheCap := strings.Repeat("é", store.MaxBody/2)
	tests := map[string]struct {
		args  []string
		stdin string
		env   map[string]string
		reply string
		sent  map[string]any
	}{
		"a body argument": {
			args: []string{"send", "boss", "done: #72"}, env: map[string]string{"HERDR_PANE_ID": "w14:p1"}, reply: ok,
			sent: map[string]any{"to": "boss", "body": "done: #72", "caller_pane": "w14:p1"},
		},
		"a body on stdin": {
			args: []string{"send", "ha-boss", "-"}, stdin: "line one\nline two\n", env: map[string]string{"HERDR_PANE_ID": "w9:p9"}, reply: ok,
			sent: map[string]any{"to": "ha-boss", "body": "line one\nline two\n", "caller_pane": "w14:p1"},
		},
		"a body on stdin at the cap": {
			args: []string{"send", "boss", "-"}, stdin: atTheCap, env: map[string]string{"HERDR_PANE_ID": "w14:p1"}, reply: ok,
			sent: map[string]any{"to": "boss", "body": atTheCap, "caller_pane": "w14:p1"},
		},
		"a body like a flag, after --": {
			args: []string{"send", "--", "boss", "-5 degrees"}, env: map[string]string{"HERDR_PANE_ID": "w14:p1"}, reply: ok,
			sent: map[string]any{"to": "boss", "body": "-5 degrees", "caller_pane": "w14:p1"},
		},
		"no pane, the worker's variable": {
			args: []string{"send", "boss", "hi"}, env: map[string]string{"HERDR_PANE_ID": "", "HERDR_AGENTISAN_WORKER": "ha-coder-1"}, reply: ok,
			sent: map[string]any{"to": "boss", "body": "hi", "worker": "ha-coder-1"},
		},
		"a refusal is printed with its code": {
			args: []string{"send", "ha-coder-9", "hi"}, env: map[string]string{"HERDR_PANE_ID": "w14:p1"}, reply: unknown,
			sent: map[string]any{"to": "ha-coder-9", "body": "hi", "caller_pane": "w14:p1"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnvWith(t, paneHerdr("w14:p1", "w9:p9"))
			sent := fakeDaemon(t, e, tc.reply)
			out, err := runStdin(t, e.lookup(tc.env), tc.stdin, tc.args...)
			if strings.Contains(tc.reply, `"ok":true`) {
				require.NoError(t, err)
			} else {
				require.Error(t, err, "a refusal exits 1")
			}
			assert.JSONEq(t, tc.reply, out)
			oneJSONObject(t, out)
			require.Len(t, sent, 1)
			var req struct {
				V    int            `json:"v"`
				Op   string         `json:"op"`
				Args map[string]any `json:"args"`
			}
			require.NoError(t, json.Unmarshal([]byte(<-sent), &req))
			assert.Equal(t, 1, req.V)
			assert.Equal(t, "send", req.Op)
			assert.Equal(t, tc.sent, req.Args)
		})
	}
}

// TestSendRefusesBeforeAsking: a command line send cannot take, a body the
// store would refuse (empty, over the cap, or not UTF-8, which the request's
// encoding would otherwise replace), no daemon, and a herdr that fails
// finding the caller's pane are refused in one JSON object, exit 1, and the
// daemon is never asked.
func TestSendRefusesBeforeAsking(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		args   []string
		stdin  string
		env    map[string]string
		daemon bool
		code   string
	}{
		"no arguments":             {args: []string{"send"}, daemon: true, code: "bad_request"},
		"no body":                  {args: []string{"send", "boss"}, daemon: true, code: "bad_request"},
		"an unquoted body":         {args: []string{"send", "boss", "done", "now"}, daemon: true, code: "bad_request"},
		"an unknown flag":          {args: []string{"send", "boss", "hi", "--project", "ha"}, daemon: true, code: "bad_request"},
		"a body like a flag":       {args: []string{"send", "boss", "-5 degrees"}, daemon: true, code: "bad_request"},
		"stdin over the cap":       {args: []string{"send", "boss", "-"}, stdin: strings.Repeat("x", store.MaxBody+1), daemon: true, code: "too_large"},
		"an argument over the cap": {args: []string{"send", "boss", strings.Repeat("x", store.MaxBody+1)}, daemon: true, code: "too_large"},
		"an empty body":            {args: []string{"send", "boss", ""}, daemon: true, code: "bad_request"},
		"a body not UTF-8":         {args: []string{"send", "boss", "a\xffb"}, daemon: true, code: "bad_request"},
		"stdin not UTF-8":          {args: []string{"send", "boss", "-"}, stdin: "a\xffb", daemon: true, code: "bad_request"},
		"a truncated character":    {args: []string{"send", "boss", "a\xc3"}, daemon: true, code: "bad_request"},
		"stdin with a NUL":         {args: []string{"send", "boss", "-"}, stdin: "a\x00b", daemon: true, code: "bad_request"},
		"no daemon":                {args: []string{"send", "boss", "hi"}, code: "daemon_unavailable"},
		"herdr failing":            {args: []string{"send", "boss", "hi"}, env: map[string]string{"HERDR_PANE_ID": "w14:p1"}, daemon: true, code: "herdr_failed"},
		"no herdr socket":          {args: []string{"send", "boss", "hi"}, env: map[string]string{"HERDR_SOCKET_PATH": ""}, code: "daemon_unavailable"},
		"no plugin state dir here": {args: []string{"send", "boss", "hi"}, env: map[string]string{"HERDR_PLUGIN_STATE_DIR": ""}, code: "daemon_unavailable"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			var asked <-chan string
			if tc.daemon {
				asked = fakeDaemon(t, e, `{"ok":true,"data":{}}`)
			}
			out, err := runStdin(t, e.lookup(tc.env), tc.stdin, tc.args...)
			require.Error(t, err, "a refusal exits 1")
			v := oneJSONObject(t, out)
			assert.Equal(t, false, v["ok"])
			errBody, _ := v["error"].(map[string]any)
			assert.Equal(t, tc.code, errBody["code"])
			assert.NotEmpty(t, errBody["message"])
			assert.Empty(t, asked, "the daemon is never asked")
		})
	}
}

// silentDaemon serves e's plugin socket as a daemon that reads each request
// and closes without an answer, as one killed after its commit would, and
// passes on each request it read.
func silentDaemon(t *testing.T, e daemonEnv) <-chan string {
	t.Helper()
	p, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(p.Dir, 0o700))
	ln, err := net.Listen("unix", p.Socket)
	require.NoError(t, err)
	got := make(chan string, 8)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			got <- line
			_ = conn.Close()
		}
	}()
	return got
}

// TestSendReportsNoAnswer: a daemon that took the request and gave no answer
// may have queued the message, so send says daemon_no_answer, never
// daemon_unavailable, whose advice is to fall back to herdr agent prompt and
// would type it twice (A52, QA #75 N4).
func TestSendReportsNoAnswer(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := silentDaemon(t, e)
	out, err := runStdin(t, e.lookup(map[string]string{}), "", "send", "boss", "done: #75")
	require.Error(t, err, "a refusal exits 1")
	v := oneJSONObject(t, out)
	assert.Equal(t, false, v["ok"])
	errBody, _ := v["error"].(map[string]any)
	assert.Equal(t, "daemon_no_answer", errBody["code"])
	assert.Contains(t, errBody["message"], "may have done it")
	require.Len(t, asked, 1, "asked once: a request the daemon took is never asked again")
	assert.Contains(t, <-asked, `"body":"done: #75"`)
}

func TestSendFileQueuesOnlyTheReference(t *testing.T) {
	t.Parallel()
	e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
	const reply = `{"ok":true,"data":{"state":"queued","id":"01J"}}`
	sent := fakeDaemon(t, e, reply)
	path := filepath.Join(t.TempDir(), "brief one.md")
	data := []byte("PRIVATE" + strings.Repeat("x", 8326-7))
	require.NoError(t, os.WriteFile(path, data, 0o600))
	out, err := runStdin(t, e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"}), "", "send", "boss", "--file", path)
	require.NoError(t, err, out)
	assert.JSONEq(t, reply, out)
	require.Len(t, sent, 1)
	wire := <-sent
	assert.NotContains(t, wire, "PRIVATE")
	var req struct {
		Op   string         `json:"op"`
		Args map[string]any `json:"args"`
	}
	require.NoError(t, json.Unmarshal([]byte(wire), &req))
	assert.Equal(t, "send", req.Op)
	assert.Equal(t, map[string]any{
		"to":          "boss",
		"caller_pane": "w14:p1",
		"body":        fmt.Sprintf(`File {"path":%q,"bytes":8326,"sha256":"%x"}`, path, sha256.Sum256(data)),
	}, req.Args)
}

func TestSendFileKeepsSavedIDAfterTooLarge(t *testing.T) {
	t.Parallel()
	e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
	lookup := e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"})
	const id = "01J00000000000000000000001"
	const reply = `{"ok":true,"data":{"id":"` + id + `","state":"queued","to":{"kind":"worker","id":"ha-coder-2"},"from":{"kind":"boss","id":"ha-boss"}}}`
	sent := fakeDaemon(t, e, reply)
	body := "PRIVATE" + strings.Repeat("x", store.MaxBody)
	for _, arg := range []string{body, "-"} {
		out, err := runStdin(t, lookup, body, "send", "--message-id", id, "--", "ha-coder-2", arg)
		require.Error(t, err)
		refusal := oneJSONObject(t, out)["error"].(map[string]any)
		assert.Equal(t, "too_large", refusal["code"])
		assert.Contains(t, refusal["message"], "herdr-agentisan send <to> --file <path>")
		assert.NotContains(t, out, "PRIVATE")
	}
	require.Empty(t, sent)
	path := filepath.Join(t.TempDir(), "shared brief")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	out, err := runStdin(t, lookup, "", "send", "--message-id", id, "--file", path, "--", "ha-coder-2")
	require.NoError(t, err, out)
	assert.JSONEq(t, reply, out)
	require.Len(t, sent, 1)
	ref := fmt.Sprintf(`File {"path":%q,"bytes":%d,"sha256":"%x"}`, path, len(body), sha256.Sum256([]byte(body)))
	assert.JSONEq(t, fmt.Sprintf(`{"v":1,"op":"send","args":{"to":"ha-coder-2","message_id":%q,"caller_pane":"w14:p1","body":%q}}`, id, ref), <-sent)
}

func TestSendTooLargeNamesFileCommand(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
	body := "PRIVATE" + strings.Repeat("x", store.MaxBody)
	for arg, reason := range map[string]string{
		body: "message body too large",
		"-":  "the body on stdin is over 8192 bytes",
	} {
		out, err := runStdin(t, e.lookup(nil), body, "send", "boss", arg)
		require.Error(t, err)
		refusal := oneJSONObject(t, out)["error"].(map[string]any)
		assert.Equal(t, "too_large", refusal["code"])
		assert.Contains(t, refusal["message"], reason)
		assert.Contains(t, refusal["message"], "original")
		assert.Contains(t, refusal["message"], "herdr-agentisan send <to> --file <path>")
		assert.NotContains(t, out, "PRIVATE")
	}
	assert.Empty(t, asked)
}

func TestSendFileRejectsAmbiguousInputBeforeAsking(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
	path := filepath.Join(t.TempDir(), "brief")
	require.NoError(t, os.WriteFile(path, []byte("PRIVATE"), 0o600))
	for _, args := range [][]string{
		{"send", "--file", path},
		{"send", "", "--file", path},
		{"send", "boss", "--file="},
		{"send", "boss", "--file", path, "--file", path},
		{"send", "boss", "-", "--file", path},
		{"send", "boss", "text", "--file", path},
		{"send", "boss", "--file", path + ".missing"},
		{"send", "boss", "--file", path, "--message-id="},
		{"send", "boss", "--file", path, "--message-id", "bad"},
	} {
		out, err := runStdin(t, e.lookup(nil), "stdin", args...)
		require.Error(t, err, args)
		refusal := oneJSONObject(t, out)["error"].(map[string]any)
		assert.Equal(t, "bad_request", refusal["code"])
		assert.NotContains(t, refusal["message"], "unknown flag")
		assert.NotContains(t, out, "PRIVATE")
	}
	assert.Empty(t, asked)
}

func TestSendFileChecksFileBeforeInvalidID(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	asked := fakeDaemon(t, e, `{"ok":true,"data":{}}`)
	path := filepath.Join(t.TempDir(), "missing")
	out, err := runStdin(t, e.lookup(nil), "", "send", "--message-id", "bad", "--file", path, "--", "boss")
	require.Error(t, err)
	refusal := oneJSONObject(t, out)["error"].(map[string]any)
	assert.Equal(t, "bad_request", refusal["code"])
	assert.Contains(t, refusal["message"], path)
	assert.Empty(t, asked)
}

// TestSendHelp names both forms and their flags.
func TestSendHelp(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	out, err := runStdin(t, e.lookup(nil), "", "send", "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "herdr-agentisan send <to> <body|->")
	assert.Contains(t, out, "herdr-agentisan send <to> --file <path>")
	assert.Contains(t, out, "--message-id")
	assert.Contains(t, out, "--state-dir")
}

func TestSendRetriesOneUnsentDial(t *testing.T) {
	t.Parallel()
	const id = "01J00000000000000000000001"
	for _, form := range []string{"plain", "stdin", "file", "id"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			p, err := daemon.PathsFor(e.stateDir, e.herdrSock)
			require.NoError(t, err)
			asked := fakeDaemon(t, e, `{"ok":true,"data":{"state":"failed"}}`)
			// Hide the listener until halfway through the retry wait.
			hidden := p.Socket + ".later"
			require.NoError(t, os.Rename(p.Socket, hidden))
			args := []string{"send", "boss", "hello"}
			want := map[string]string{"to": "boss", "body": "hello"}
			switch form {
			case "stdin":
				args[2] = "-"
			case "id":
				args = append(args, "--message-id", id)
				want["message_id"] = id
			case "file":
				file := filepath.Join(t.TempDir(), "brief")
				require.NoError(t, os.WriteFile(file, []byte("hello"), 0o600))
				args = []string{"send", "boss", "--file", file}
				want["body"] = fmt.Sprintf(`File {"path":%q,"bytes":5,"sha256":"%x"}`, file, sha256.Sum256([]byte("hello")))
			}
			synctest.Test(t, func(t *testing.T) {
				time.AfterFunc(50*time.Millisecond, func() { assert.NoError(t, os.Rename(hidden, p.Socket)) })
				start := time.Now()
				out, err := runStdin(t, e.lookup(nil), "hello", args...)
				require.NoError(t, err, out)
				assert.Equal(t, 100*time.Millisecond, time.Since(start))
				assert.Contains(t, out, "failed")
			})
			require.Len(t, asked, 1, "never replay a failed row")
			var req struct{ Args map[string]string }
			require.NoError(t, json.Unmarshal([]byte(<-asked), &req))
			assert.Equal(t, want, req.Args)
		})
	}
}

func TestSendSecondMissKeepsAdvice(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		out, err := runStdin(t, e.lookup(nil), "", "send", "boss", "hello")
		require.Error(t, err)
		assert.Equal(t, 100*time.Millisecond, time.Since(start))
		assert.Contains(t, out, "daemon_unavailable")
		assert.Contains(t, out, "run the daemon-restart action")
	})
}
