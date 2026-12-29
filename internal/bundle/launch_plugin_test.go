package bundle_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/bundle"
)

// TestLocateStartsThePluginsServer: a repo with the plugin in place of the
// bundle starts the server from the one install directory claude names, with -B
// so that python writes no bytecode into it. The directory does not exist here:
// nothing in it is read.
func TestLocateStartsThePluginsServer(t *testing.T) { //nolint:paralleltest // sets PATH and the environment
	uv := withUV(t)
	claude := filepath.Join(filepath.Dir(uv), "claude")
	require.NoError(t, os.WriteFile(claude, []byte("#!/bin/sh\nprintf '%s\\n' \"$LIST\"\n"), 0o700)) //nolint:gosec // a stand-in
	root := filepath.Join(t.TempDir(), "plugin cache", "0.37.1")
	row := func(path string, enabled bool) map[string]any {
		return map[string]any{"id": "agentisan-skills@nerds-run", "scope": "user", "enabled": enabled, "installPath": path}
	}
	tests := []struct {
		name string
		rows []map[string]any
		want error
	}{
		{"one row", []map[string]any{row(root, true)}, nil},
		{"two rows, one root", []map[string]any{row(root, true), row(root, true)}, nil},
		{"a disabled row beside it", []map[string]any{row(root, true), row(root+"-old", false)}, nil},
		{"two roots", []map[string]any{row(root, true), row(root+"-old", true)}, bundle.ErrPluginStage},
		{"a relative root", []map[string]any{row("cache/0.37.1", true)}, bundle.ErrPluginStage},
		{"no root", []map[string]any{row("", true)}, bundle.ErrPluginStage},
		{"not enabled", []map[string]any{row(root, false)}, bundle.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := json.Marshal(tt.rows)
			require.NoError(t, err)
			t.Setenv("LIST", string(list))
			repo := t.TempDir()
			l, err := bundle.Locate(repo, "v1.2.3")
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{
				uv, "--directory", repo, "--no-config", "run", "--no-project", "--isolated", "--no-env-file",
				"--with-editable", filepath.Join(root, "scripts"),
				"--", "python", "-IB", "-m", "agentisan.mcp.server",
			}, l.Argv)
			assert.Equal(t, repo, l.Dir)
		})
	}
}
