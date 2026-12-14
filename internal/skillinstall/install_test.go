package skillinstall_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/skills"
)

// installed lists dir's files, relative and slash-separated, with their bytes.
func installed(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, rerr := os.ReadFile(p) // #nosec G304 -- the test's own temp tree
			rel, _ := filepath.Rel(dir, p)
			got[filepath.ToSlash(rel)], err = string(raw), rerr
		}
		return err
	}))
	return got
}

// TestInstallWritesTheEmbeddedSkill: the three embedded pages, byte for byte
// and nothing else, under .claude/skills/herdr-workforce, and no temp folder.
func TestInstallWritesTheEmbeddedSkill(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	dir, err := skillinstall.Install(project)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(project, ".claude", "skills", skillinstall.Name), dir)
	want := installed(t, filepath.Join(project, ".claude", "skills", skillinstall.Name))
	require.Len(t, want, 3)
	for name, body := range want {
		raw, err := skills.FS.ReadFile(skillinstall.Name + "/" + name)
		require.NoError(t, err)
		assert.Equal(t, string(raw), body, name)
	}
	entries, err := os.ReadDir(filepath.Join(project, ".claude", "skills"))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "only the skill under .claude/skills")
}

// TestInstallRefuses: every refusal names its sentinel and leaves no skill.
func TestInstallRefuses(t *testing.T) {
	t.Parallel()
	_, err := skillinstall.Install("")
	require.ErrorIs(t, err, skillinstall.ErrProject, "an empty name is not the working directory")
	skillsDir := func(p string) string { return filepath.Join(p, ".claude", "skills") }
	tests := map[string]struct {
		setup func(project string)
		want  error
	}{
		"an empty skill folder": {func(p string) {
			require.NoError(t, os.MkdirAll(filepath.Join(skillsDir(p), skillinstall.Name), 0o750))
		}, skillinstall.ErrOccupied},
		"a symlinked skills folder": {func(p string) {
			require.NoError(t, os.Mkdir(filepath.Join(p, ".claude"), 0o750))
			require.NoError(t, os.Symlink(t.TempDir(), skillsDir(p)))
		}, skillinstall.ErrPath},
		".claude a file": {func(p string) { require.NoError(t, os.WriteFile(filepath.Join(p, ".claude"), nil, 0o600)) }, skillinstall.ErrPath},
		"a file as the project": {func(p string) {
			require.NoError(t, os.Remove(p))
			require.NoError(t, os.WriteFile(p, nil, 0o600))
		}, skillinstall.ErrProject},
		"no project": {func(p string) { require.NoError(t, os.Remove(p)) }, skillinstall.ErrProject},
		"a bundle ledger, never read": {func(p string) {
			require.NoError(t, os.MkdirAll(skillsDir(p), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(skillsDir(p), ".agentisan-owned-skills.json"), []byte(`{"files":[{"path":"herdr-workforce/SKILL.md"}]}`), 0o600))
		}, nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project := t.TempDir()
			tc.setup(project)
			_, err := skillinstall.Install(project)
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
			assert.NoFileExists(t, filepath.Join(skillsDir(project), skillinstall.Name, "SKILL.md"))
		})
	}
}

// TestInstallNamesTheFolderToRemove: an existing skill folder, whatever is
// in it, is refused by its absolute path, left as it was, for its owner to
// remove.
func TestInstallNamesTheFolderToRemove(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	dest := filepath.Join(project, ".claude", "skills", skillinstall.Name)
	require.NoError(t, os.MkdirAll(dest, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte("theirs"), 0o600))
	_, err := skillinstall.Install(project)
	require.ErrorIs(t, err, skillinstall.ErrOccupied)
	assert.Contains(t, err.Error(), dest+" exists; the owner must remove it before installing")
	assert.Equal(t, map[string]string{"SKILL.md": "theirs"}, installed(t, dest))
}

// TestInstallLeavesNothingOnAFailedPublish: a publish whose rename fails
// leaves no skill folder and removes its temp folder.
func TestInstallLeavesNothingOnAFailedPublish(t *testing.T) {
	project := t.TempDir()
	skillinstall.SetRename(t, func(string, string) error { return errors.New("denied") })
	_, err := skillinstall.Install(project)
	require.Error(t, err)
	entries, err := os.ReadDir(filepath.Join(project, ".claude", "skills"))
	require.NoError(t, err)
	assert.Empty(t, entries, "no skill folder and no temp folder left")
}

// TestInstallHasOneWinner: of simultaneous installs, one wins and the rest
// are refused as occupied.
func TestInstallHasOneWinner(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = skillinstall.Install(project) })
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else {
			require.ErrorIs(t, err, skillinstall.ErrOccupied)
		}
	}
	assert.Equal(t, 1, won)
}
