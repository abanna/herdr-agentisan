package report_test

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// claudeLineage is a whole lineage of a turn hook that Claude ran.
func claudeLineage() *report.Lineage {
	return report.ReadLineage(5000, newProcTable(oursProcs()).stat).WithCmdline(argv(claudeArgv))
}

// turnTokens runs a turn hook with the payload in a pane whose processes hold
// the hook, and returns the tokens herdr was sent, nil for no report.
func turnTokens(t *testing.T, lineage *report.Lineage, payload string) (map[string]string, error) {
	t.Helper()
	srv := herdrtest.Start(t, fakeHerdr([]fakePane{{id: "w15:p4", shell: 600, pgid: 900, fg: []uint32{5000, 900}}}))
	pane := report.Pane{SocketPath: srv.Path, PaneID: "w15:p4", Lineage: lineage, Now: reportedAt}
	_, err := report.Turn(t.Context(), herdr.Client{SocketPath: srv.Path}, pane, strings.NewReader(payload))
	var tokens map[string]string
	for _, r := range srv.Requests() {
		if r.Method == reportM {
			var p modeParams
			require.NoError(t, json.Unmarshal(r.Params, &p))
			assert.Equal(t, uint64(86_400_000), p.TTLMs)
			assert.NotEmpty(t, p.Tokens, "herdr refuses a report that sets nothing")
			if _, isMode := p.Tokens["mode"]; isMode {
				assert.Len(t, p.Tokens, 1, "the mode goes alone")
				assert.Equal(t, []any{"agentisan", uint64(900)}, []any{p.Source, p.Seq})
			} else {
				assert.Equal(t, []any{"agentisan", uint64(0)}, []any{p.Source, p.Seq})
			}
			if tokens == nil {
				tokens = map[string]string{}
			}
			maps.Copy(tokens, p.Tokens)
		}
	}
	return tokens, err
}

// modeParams is a report's parameters with the seq herdr orders it by.
type modeParams struct {
	stageParams

	Seq uint64 `json:"seq"`
}

// withMode is a Claude's Stop with text as its final message and raw, JSON,
// as its permission_mode.
func withMode(raw, text string) string {
	return strings.Replace(claudeStop(text), `"permission_mode":"default"`, `"permission_mode":`+raw, 1)
}

// TestTurnReportsAClaudesMode (#280): a Claude's permission mode and the
// milliseconds of its report go with every prompt and Stop, alone when the
// turn states nothing, so the item and stage then stay as they are.
func TestTurnReportsAClaudesMode(t *testing.T) {
	t.Parallel()
	const at = "@1761066000900"
	for name, tc := range map[string]struct {
		payload string
		want    map[string]string
	}{
		"a Stop that states nothing":   {claudeStop("Done, no line."), map[string]string{"mode": "default" + at}},
		"a prompt that states nothing": {claudePrompt("go on"), map[string]string{"mode": "default" + at}},
		"beside a stage":               {withMode(`"plan"`, "BOSS: done"), map[string]string{"mode": "plan" + at, "stage": "done", "stage_at": "1761066000"}},
		"beside a new item":            {claudePrompt("item: NERD-1"), map[string]string{"mode": "default" + at, "item": "NERD-1", "stage": "", "stage_at": ""}},
		"a mode this build lacks":      {withMode(`"someNewMode"`, ""), map[string]string{"mode": "someNewMode" + at}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := turnTokens(t, claudeLineage(), tc.payload)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestTurnDropsAModeItCannotRead (#280): a mode of an unknown shape is not
// reported and costs the turn nothing else.
func TestTurnDropsAModeItCannotRead(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"null": "null", "empty": `""`, "a number": "7", "an object": `{"name":"auto"}`,
		"two words": `"accept edits"`, "a tab": `"au\tto"`, "past the bound": strconv.Quote(strings.Repeat("x", 25)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := turnTokens(t, claudeLineage(), withMode(raw, "BOSS: done"))
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"stage": "done", "stage_at": "1761066000"}, got)

			got, err = turnTokens(t, claudeLineage(), withMode(raw, "no line"))
			require.ErrorIs(t, err, report.ErrNothingStated)
			assert.Nil(t, got)
		})
	}
}

// TestTurnNeverReportsACodexMode (#280): a Codex's payload has a permission
// mode too, so one goes out only when the hook's lineage shows no Codex. With
// no lineage, as off Linux and macOS, nothing tells the two agents apart.
func TestTurnNeverReportsACodexMode(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lineage *report.Lineage
		payload func(text string) string
	}{
		"a Codex, whole lineage": {codexLineage(embeddedProcs(), embeddedArgv), func(s string) string { return codexStop(strconv.Quote(s)) }},
		"a Codex, no lineage":    {nil, func(s string) string { return codexStop(strconv.Quote(s)) }},
		"a Claude, no lineage":   {nil, claudeStop},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := turnTokens(t, tc.lineage, tc.payload("no line"))
			require.ErrorIs(t, err, report.ErrNothingStated)
			assert.Nil(t, got)

			got, err = turnTokens(t, tc.lineage, tc.payload("BOSS: done"))
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"stage": "done", "stage_at": "1761066000"}, got)
		})
	}
}

// TestTurnSendsNoModeItCannotPlace (#280): a subagent's turn reports nothing,
// and neither does one whose lineage holds a process it cannot read, which may be
// a Codex.
func TestTurnSendsNoModeItCannotPlace(t *testing.T) {
	t.Parallel()
	subagent := strings.Replace(claudePrompt("go on"), "{", `{"agent_id":"a1",`, 1)
	got, err := turnTokens(t, claudeLineage(), subagent)
	require.ErrorIs(t, err, report.ErrSubagent)
	assert.Nil(t, got)

	got, err = turnTokens(t, ours(), claudeStop("no line"))
	require.ErrorIs(t, err, report.ErrNothingStated)
	assert.Nil(t, got)
}
