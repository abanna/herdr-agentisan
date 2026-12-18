package settings_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
)

func TestReadInPaths(t *testing.T) {
	t.Parallel()
	dir, repo := t.TempDir(), newRepo(t)
	const app = "schema_version = 1\n[projects.app]\nrepo = \"REPO\"\nshort = \"ap\"\n"
	writeFile(t, dir, settings.FileName, app+"[projects.app.read_in]\nrules='/a b'\nprogress='/c'\n", repo)
	writeFile(t, repo, settings.RepoFileName, "schema_version = 1\n[read_in]\nrules='/bad'\n", repo)
	rules, progress, err := settings.ReadInPaths(dir, "app")
	require.NoError(t, err)
	require.Equal(t, "/a b", rules)
	require.Equal(t, "/c", progress)
	rules, progress, err = settings.ReadInPaths(dir, "other")
	require.NoError(t, err)
	require.Empty(t, rules)
	require.Empty(t, progress)
	opts := settings.LoadOptions{ConfigDir: dir, Project: "app", LookupEnv: envOf(nil)}
	_, err = settings.Load(opts)
	require.ErrorIs(t, err, settings.ErrUnknownKey)
	opts.Project, opts.Set = "", []string{"read_in.progress=\"/bad\""}
	_, err = settings.Load(opts)
	require.ErrorIs(t, err, settings.ErrUnknownKey)
	writeFile(t, dir, settings.FileName, app+"[read_in]\nrules='/bad'\n", repo)
	_, _, err = settings.ReadInPaths(dir, "app")
	require.ErrorIs(t, err, settings.ErrUnknownKey)
}
