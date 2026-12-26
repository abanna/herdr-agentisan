package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// runTurn executes `report turn` with stdin and returns everything the
// command wrote to stdout and stderr together.
func runTurn(ctx context.Context, stdin string) (string, error) {
	root := cli.Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs([]string{"report", "turn"})
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

// claudeLineage is testLineage with what each process runs under Claude: the
// hook, the shell Claude ran it through, claude and the pane shell.
func claudeLineage() *report.Lineage {
	argv := map[int][]string{5000: {"herdr-agentisan", "report", "turn"}, 4999: {"sh", "-c", "herdr-agentisan report turn"}, 900: {"claude"}, 600: {"-zsh"}}
	return testLineage().WithCmdline(func(pid int) ([]string, error) { return argv[pid], nil })
}

// TestReportTurnPushesItemAndStage: a Claude Stop hook's payload sets the
// stage its final line states, and a prompt's new item sets the item and
// clears the old stage; neither prints a byte, since Claude adds a prompt
// hook's stdout to the prompt.
func TestReportTurnPushesItemAndStage(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		stdin  string
		tokens map[string]string
		log    string
	}{
		"a Stop":             {stdin: `{"hook_event_name":"Stop","last_assistant_message":"Done.\n\nBOSS: PR #52 open"}`, tokens: map[string]string{"stage": "PR #52 open", "stage_at": stageAtNow}, log: `"stage":"PR #52 open"`},
		"a UserPromptSubmit": {stdin: `{"hook_event_name":"UserPromptSubmit","prompt":"item: NERD-5334\nGo."}`, tokens: map[string]string{"item": "NERD-5334", "item_at": stageAtNow, "stage": "", "stage_at": ""}, log: `"cleared":true`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, paneHerdr("w14:p1"))
			var logs bytes.Buffer

			out, err := runTurn(cli.WithLineage(reportCtx(t, srv.Path, "w14:p1", &logs), claudeLineage), tc.stdin)
			require.NoError(t, err)
			assert.Empty(t, out)
			assert.Equal(t, []map[string]string{tc.tokens}, stageTokens(t, srv.Requests()))
			assert.Contains(t, logs.String(), `"reported_to":"w14:p1"`)
			assert.Contains(t, logs.String(), tc.log)
		})
	}
}

// TestReportTurnDoesNothing: every refusal exits 0, prints nothing, calls no
// herdr and leaves its reason in the debug log.
func TestReportTurnDoesNothing(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		pane    string
		lineage func() *report.Lineage
		stdin   string
		want    error
	}{
		"outside a pane":            {stdin: `{"hook_event_name":"Stop","last_assistant_message":"BOSS: x"}`, want: report.ErrNotInPane},
		"a turn with no line":       {pane: "w14:p1", stdin: `{"hook_event_name":"Stop","permission_mode":"auto","last_assistant_message":"Done."}`, want: report.ErrNothingStated},
		"a subagent's hook":         {pane: "w14:p1", stdin: `{"hook_event_name":"Stop","agent_id":"a1","last_assistant_message":"BOSS: x"}`, want: report.ErrSubagent},
		"run by Codex's app-server": {pane: "w14:p1", lineage: codexLineage(true), stdin: `{"hook_event_name":"Stop","last_assistant_message":"BOSS: x"}`, want: report.ErrCodexDaemon},
		"not a hook payload":        {pane: "w14:p1", stdin: `[]`, want: report.ErrMalformed},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := herdrtest.Start(t, paneHerdr("w14:p1"))
			var logs bytes.Buffer
			lineage := tc.lineage
			if lineage == nil {
				lineage = claudeLineage
			}

			out, err := runTurn(cli.WithLineage(reportCtx(t, srv.Path, tc.pane, &logs), lineage), tc.stdin)
			require.NoError(t, err)
			assert.Empty(t, out)
			assert.Empty(t, srv.Requests(), "no herdr call")
			assert.Contains(t, logs.String(), tc.want.Error(), "the reason goes to the debug log")
			assert.Contains(t, logs.String(), "report turn: ended with an error")
		})
	}
}

func TestReportTurnIgnoresPermissionMode(t *testing.T) {
	t.Parallel()
	srv := herdrtest.Start(t, paneHerdr("w14:p1"))
	var logs bytes.Buffer
	ctx := cli.WithLineage(reportCtx(t, srv.Path, "w14:p1", &logs), claudeLineage)
	_, err := runTurn(ctx, `{"hook_event_name":"Stop","permission_mode":"auto","last_assistant_message":"item: NERD-5815\nBOSS: done"}`)
	require.NoError(t, err)
	assert.Equal(t, []map[string]string{{"item": "NERD-5815", "item_at": stageAtNow, "stage": "done", "stage_at": stageAtNow}}, stageTokens(t, srv.Requests()))
}

// TestClaudeHookSnippetRunsReportTurn keeps the documented Claude hooks
// (sample and README) runnable: both turn edges run the real `report turn`
// command, asynchronously, under a timeout, and a session's start and a turn's
// end the real `board wait --wake`, as a hook that may wake Claude, for longer
// than the 600 s Claude Code ends one at by default (A90).
func TestClaudeHookSnippetRunsReportTurn(t *testing.T) {
	t.Parallel()
	sample, err := os.ReadFile(filepath.Join("..", "..", "docs", "config", "claude-hooks.example.json"))
	require.NoError(t, err)

	type handler struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
		Async   bool   `json:"async"`
		Rewake  bool   `json:"asyncRewake"`
	}
	type group struct {
		Hooks []handler `json:"hooks"`
	}
	var cfg struct {
		Hooks struct {
			SessionStart     []group `json:"SessionStart"`
			UserPromptSubmit []group `json:"UserPromptSubmit"`
			Stop             []group `json:"Stop"`
		} `json:"hooks"`
	}
	dec := json.NewDecoder(bytes.NewReader(sample))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&cfg))

	for event, groups := range map[string][]group{"UserPromptSubmit": cfg.Hooks.UserPromptSubmit, "Stop": cfg.Hooks.Stop} {
		require.Len(t, groups, 1, event)
		require.NotEmpty(t, groups[0].Hooks, event)
		h := groups[0].Hooks[0]
		assert.Equal(t, handler{Type: "command", Command: "herdr-agentisan report turn", Timeout: h.Timeout, Async: true}, h,
			"%s: async, so no stdout reaches Claude's prompt and herdr's latency stays out of the turn", event)
		assert.Positive(t, h.Timeout, event)
	}
	wake := []handler{{Type: "command", Command: "herdr-agentisan board wait --wake", Timeout: 7 * 24 * 60 * 60, Rewake: true}}
	assert.Equal(t, []group{{Hooks: wake}}, cfg.Hooks.SessionStart)
	assert.Equal(t, wake, cfg.Hooks.Stop[0].Hooks[1:])
	assert.Len(t, cfg.Hooks.UserPromptSubmit[0].Hooks, 1)
	sub, _, err := cli.Root().Find([]string{"report", "turn"})
	require.NoError(t, err)
	assert.Equal(t, "turn", sub.Name())
	sub, _, err = cli.Root().Find([]string{"board", "wait"})
	require.NoError(t, err)
	assert.NotNil(t, sub.Flags().Lookup("wake"))

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(string(readme), -1)
	require.Len(t, blocks, 1, "README shows the Claude hooks")
	assert.Equal(t, string(sample), blocks[0][1], "README and the sample show the same hooks")
}

// TestCodexTurnHookSnippetRunsReportTurn keeps the documented Codex turn
// hooks runnable and apart from A43's: Stop and UserPromptSubmit each run the
// real `report turn`, asynchronously, under a timeout, in a group of its own,
// so `codex hooks` never finds one beside `report codex`; and README and
// `report turn`'s help name the sample, the help never A43's ctx hooks, in
// lines that fit 80 columns.
func TestCodexTurnHookSnippetRunsReportTurn(t *testing.T) {
	t.Parallel()
	sample, err := os.ReadFile(filepath.Join("..", "..", "docs", "config", "codex-turn-hooks.example.toml"))
	require.NoError(t, err)

	type handler struct {
		Type    string `toml:"type"`
		Command string `toml:"command"`
		Timeout int    `toml:"timeout"`
		Async   bool   `toml:"async"`
	}
	type group struct {
		Matcher *string   `toml:"matcher"`
		Hooks   []handler `toml:"hooks"`
	}
	var cfg struct {
		Hooks map[string][]group `toml:"hooks"`
	}
	dec := toml.NewDecoder(bytes.NewReader(sample))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&cfg))

	require.Len(t, cfg.Hooks, 2, "Stop and UserPromptSubmit, and no ctx hook")
	for _, event := range []string{"Stop", "UserPromptSubmit"} {
		groups := cfg.Hooks[event]
		require.Len(t, groups, 1, event)
		assert.Nil(t, groups[0].Matcher, event)
		require.Len(t, groups[0].Hooks, 1, "%s: a group of its own, never beside report codex", event)
		h := groups[0].Hooks[0]
		assert.Equal(t, handler{Type: "command", Command: "herdr-agentisan report turn", Timeout: h.Timeout, Async: true}, h,
			"%s: async, so a Stop hook's stray stdout never fails it", event)
		assert.Positive(t, h.Timeout, event)
	}

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)
	assert.Contains(t, string(readme), "(docs/config/codex-turn-hooks.example.toml)")

	sub, _, err := cli.Root().Find([]string{"report", "turn"})
	require.NoError(t, err)
	assert.Contains(t, sub.Long, "docs/config/codex-turn-hooks.example.toml")
	assert.NotContains(t, sub.Long, "docs/config/codex-hooks.example.toml", "codex hooks installs those, not the turn hooks")
	for line := range strings.Lines(sub.Long) {
		assert.LessOrEqual(t, utf8.RuneCountInString(strings.TrimSuffix(line, "\n")), 80, "%q", line)
	}
}

// TestReportTurnTakesCodexsPayload: Codex's Stop, with its null final
// message on a turn that ended with none, goes through the same command.
func TestReportTurnTakesCodexsPayload(t *testing.T) {
	t.Parallel()
	for message, tokens := range map[string][]map[string]string{
		strconv.Quote("item: NERD-5334\nSTATUS: waiting on QA"): {{"item": "NERD-5334", "item_at": stageAtNow, "stage": "waiting on QA", "stage_at": stageAtNow}},
		"null": nil,
	} {
		srv := herdrtest.Start(t, paneHerdr("w15:p4"))
		var logs bytes.Buffer
		stdin := `{"session_id":"019a","turn_id":"t1","hook_event_name":"Stop","model":"gpt-5.5","last_assistant_message":` + message + `}`

		out, err := runTurn(cli.WithLineage(reportCtx(t, srv.Path, "w15:p4", &logs), codexLineage(false)), stdin)
		require.NoError(t, err)
		assert.Empty(t, out)
		assert.Equal(t, tokens, stageTokens(t, srv.Requests()), message)
	}
}
