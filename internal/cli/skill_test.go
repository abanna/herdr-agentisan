package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/skillinstall"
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
