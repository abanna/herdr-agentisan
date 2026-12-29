package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/bundle"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/testtmp"
)

func TestPluginConfigAndStageRead(t *testing.T) {
	repo, dir := repoAndWorkDir(t)
	cfg := t.TempDir()
	const project = `schema_version = 1
[projects.app]
repo = %q
short = "ap"
[projects.app.agent.codex]
command = ["codex","--no-daemon","-c","plugins.agentisan@personal.enabled=true"]
`
	require.NoError(t, os.WriteFile(filepath.Join(cfg, settings.FileName), []byte(fmt.Sprintf(project, repo)), 0o600))
	t.Setenv("TMPDIR", testtmp.Disk())
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("EXPECTED", repo)
	t.Setenv("LIST", `[{"id":"agentisan-skills@nerds-run","scope":"user","enabled":true}]`)
	const script = `#!/bin/sh
[ "$PWD" = "$EXPECTED" ] && [ "$*" = "plugin list --json" ] || exit 1
printf '%s\n' "$LIST"
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700))
	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--project", "app", "--config-dir", cfg)
	assert.NoError(t, err)
	assert.Contains(t, out, `["codex", "--no-daemon", "-c", "plugins.agentisan@personal.enabled=true"]`)
	args := []string{"stage", "read", "--repo", repo, "--work-dir", dir}
	out, err = runBundle(t.Context(), args...)
	assert.NoError(t, err)
	assert.Equal(t, "stage unknown\n", out)
	_, err = runBundle(t.Context(), "stage", "read", "--repo", repo, "--work-dir", t.TempDir())
	assert.ErrorIs(t, err, bundle.ErrRefused)
	t.Setenv("LIST", "[]")
	_, err = runBundle(t.Context(), args...)
	assert.ErrorIs(t, err, bundle.ErrUnavailable)
	_, err = runCtx(configCtx(t, nil, nil), "config", "resolve", "--project", "app", "--config-dir", cfg)
	assert.ErrorIs(t, err, settings.ErrBypassesAgentisan)
	assert.ErrorContains(t, err, "not installed")
}
