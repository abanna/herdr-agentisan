package skillinstall_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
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
	fsys := os.DirFS(dir)
	require.NoError(t, fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, rerr := fs.ReadFile(fsys, p)
			got[p], err = string(raw), rerr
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

// TestInstallLeavesNothingOnAFailedPublish: a rename refused as on a
// filesystem without no-replace is a publish error, not occupied, and leaves
// no skill folder and no temp folder.
func TestInstallLeavesNothingOnAFailedPublish(t *testing.T) {
	for _, errno := range []error{syscall.EINVAL, syscall.ENOSYS, syscall.ENOTSUP} {
		project := t.TempDir()
		skillinstall.SetRename(t, func(string, string) error { return errno })
		_, err := skillinstall.Install(project)
		require.ErrorIs(t, err, errno)
		assert.NotErrorIs(t, err, skillinstall.ErrOccupied)
		entries, err := os.ReadDir(filepath.Join(project, ".claude", "skills"))
		require.NoError(t, err)
		assert.Empty(t, entries, "no skill folder and no temp folder left")
	}
}

// TestInstallRefusesAFolderMadeBeforePublication: an empty folder or a file
// another process makes at the destination after the check is refused as
// occupied, naming it, and left as it was.
func TestInstallRefusesAFolderMadeBeforePublication(t *testing.T) {
	for name, made := range map[string]func(string) error{
		"empty folder": func(p string) error { return os.Mkdir(p, 0o750) },
		"file":         func(p string) error { return os.WriteFile(p, []byte("theirs"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			dest := filepath.Join(project, ".claude", "skills", skillinstall.Name)
			publish := skillinstall.Rename()
			skillinstall.SetRename(t, func(stage, to string) error {
				require.NoError(t, made(to))
				return publish(stage, to)
			})
			_, err := skillinstall.Install(project)
			require.ErrorIs(t, err, skillinstall.ErrOccupied)
			assert.Contains(t, err.Error(), dest+" exists")
			if info, serr := os.Lstat(dest); assert.NoError(t, serr) && info.IsDir() {
				assert.Empty(t, installed(t, dest), "the empty folder stays empty")
			} else {
				raw, rerr := os.ReadFile(dest)
				assert.Equal(t, "theirs", string(raw), rerr)
			}
		})
	}
}

// TestInstallRefusesAProjectThatResolvesElsewhere: a name the kernel takes
// to another folder than its cleaned form (a symlink, then ..) is refused,
// naming both, and nothing is written in either.
func TestInstallRefusesAProjectThatResolvesElsewhere(t *testing.T) {
	root := t.TempDir()
	home, src := filepath.Join(root, "home"), filepath.Join(root, "work", "app", "src")
	require.NoError(t, os.MkdirAll(home, 0o750))
	require.NoError(t, os.MkdirAll(src, 0o750))
	link := filepath.Join(home, "app-src")
	require.NoError(t, os.Symlink(src, link))
	for name, tc := range map[string]struct{ cwd, pwd, arg string }{
		"absolute":                       {root, root, link + "/.."},
		"relative":                       {home, home, "app-src/.."},
		"working folder entered by link": {src, link, ".."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(tc.cwd)
			t.Setenv("PWD", tc.pwd)
			_, err := skillinstall.Install(tc.arg)
			require.ErrorIs(t, err, skillinstall.ErrProject)
			assert.Contains(t, err.Error(), home+", named "+tc.arg)
			assert.NoDirExists(t, filepath.Join(home, ".claude"))
			assert.NoDirExists(t, filepath.Join(root, "work", "app", ".claude"))
		})
	}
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
