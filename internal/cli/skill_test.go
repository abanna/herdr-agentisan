package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/internal/workforce"
	"github.com/abanna/herdr-agentisan/skills"
)

// TestSkillInstall: skill install prints the skill's absolute folder, which
// holds the page and both references, none naming the bundle's Python
// helpers; a second install is refused, nonzero, and so is a missing flag.
func TestSkillInstall(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	out, err := run(t, "skill", "install", "--project-dir", project)
	require.NoError(t, err)
	dir := filepath.Join(project, ".claude", "skills", "herdr-workforce")
	assert.Equal(t, dir+"\n", out)
	for _, name := range []string{"SKILL.md", "references/boss-loop.md", "references/messaging.md"} {
		raw, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the test's own temp tree
		require.NoError(t, err)
		assert.NotRegexp(t, `agentisan\.herdr|from agentisan|import agentisan|herdr_send\.py|workforce\.py`, string(raw), name)
	}
	_, err = run(t, "skill", "install", "--project-dir", project)
	require.ErrorIs(t, err, skillinstall.ErrOccupied)
	_, err = run(t, "skill", "install")
	require.Error(t, err)
}

// TestSkillSettleTimesMatchTheDaemon: the skill's "After an unknown outcome"
// table waits out, for each command, the daemon's re-ask window, the op's
// own budget (daemon.OpBudget) and the 5 s exchange (internal/daemon's
// ioTimeout), rounded up by less than a minute.
func TestSkillSettleTimesMatchTheDaemon(t *testing.T) {
	t.Parallel()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(page), "## After an unknown outcome\n")
	require.True(t, ok, "SKILL.md has no After an unknown outcome section")
	section, _, _ = strings.Cut(section, "\n## ")
	const exchange = 5 * time.Second
	rows := map[string][]string{
		"| `team status`, `worker retire`, `send`, `board read` |": {daemon.OpTeamStatus, daemon.OpWorkerRetire, daemon.OpSend, daemon.OpBoardRead},
		"| `team up`, `worker spawn` |":                            {daemon.OpTeamUp, daemon.OpWorkerSpawn},
		"| `worker retire --after-handoff` |":                      {daemon.OpWorkerRetire + " after_handoff"},
	}
	for row, ops := range rows {
		_, rest, ok := strings.Cut(section, row)
		require.True(t, ok, "no row %s", row)
		cell, _, _ := strings.Cut(rest, "|")
		settled, err := time.ParseDuration(strings.NewReplacer(" min", "m", " s", "s").Replace(strings.TrimSpace(cell)))
		require.NoError(t, err, row)
		var budget time.Duration
		for _, op := range ops {
			name, args, _ := strings.Cut(op, " ")
			budget = max(budget, daemon.OpBudget(name, json.RawMessage(`{"`+args+`":true}`)))
		}
		least := daemon.NotReadyWindow + budget + exchange
		assert.GreaterOrEqual(t, settled, least, row)
		assert.Less(t, settled, least+time.Minute, row)
	}
}

// TestSkillRetireRuleNamesTheStatusField: the skill lets a retire be
// repeated only when team status lists the id with "recorded": true, the
// field workforce.Member encodes for a live row binding the pane (#245).
func TestSkillRetireRuleNamesTheStatusField(t *testing.T) {
	t.Parallel()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, section, _ := strings.Cut(string(page), "## After an unknown outcome\n")
	section, _, _ = strings.Cut(section, "\n## ")
	assert.Contains(t, section, "`\"recorded\": true`")
	assert.Contains(t, section, "`\"recorded\": false`")
	raw, err := json.Marshal(workforce.Member{ID: "ha-coder-1", Recorded: true})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"recorded":true`)
}
