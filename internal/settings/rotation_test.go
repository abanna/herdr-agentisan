package settings_test

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
)

func TestTokenCeilingByProjectAndGroup(t *testing.T) {
	t.Parallel()
	repo, dir := newRepo(t), t.TempDir()
	writeFile(t, dir, settings.FileName, `schema_version = 1
groups.review = { workers = 1, slots = 2, rotation = { token_ceiling = 84000 } }
[rotation]
token_ceiling = 200000
[projects.app]
repo = "REPO"
short = "a"
rotation.token_ceiling = 400000
[projects.app.groups.qa]
workers = 1
slots = 2
rotation.thresholds = [30, 50, 80]
[projects.app.groups.coder]
workers = 1
slots = 2
rotation.token_ceiling = 550000
`, repo)
	opts := settings.LoadOptions{ConfigDir: dir, Project: "app", LookupEnv: envOf(nil)}
	opts.Set = []string{"rotation.token_ceiling=140000", "groups.coder.rotation.token_ceiling=125000"}
	got, err := settings.Rotations(opts)
	require.NoError(t, err)
	require.Empty(t, got.Unread)
	app := got.For("app")
	assert.Equal(t, []int{40, 40, 40}, app.ForWindow("", "claude", 1000000))
	assert.Equal(t, []int{30, 40, 40}, app.ForWindow("qa", "claude", 1000000))
	assert.Equal(t, []int{55, 55, 55}, app.ForWindow("coder", "claude", 1000000))
	assert.Equal(t, []int{20, 20, 20}, got.For("other").ForWindow("", "claude", 1000000))
	assert.Equal(t, []int{30, 50, 80}, app.ForWindow("qa", "claude", 0))
	assert.Equal(t, []int{55, 65, 75}, app.For(""), "a pane cannot change the shared triple")

	cfg, err := settings.Load(opts)
	require.NoError(t, err)
	t.Run("flags", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 140000, cfg.Profile.Rotation.TokenCeiling)
		assert.Equal(t, 125000, cfg.Profile.Groups["coder"].Rotation.TokenCeiling)
		assert.Equal(t, settings.LayerFlag, cfg.Sources["rotation.token_ceiling"])
		assert.Equal(t, settings.LayerFlag, cfg.Sources["groups.coder.rotation.token_ceiling"])
	})
	t.Run("shared", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 84000, cfg.Profile.Groups["review"].Rotation.TokenCeiling)
		assert.Equal(t, settings.LayerShared, cfg.Sources["groups.review.rotation.token_ceiling"])
		assert.Equal(t, []int{28, 28, 28}, app.ForWindow("review", "claude", 300000))
	})
}

func TestTokenCeilingOnCodexScale(t *testing.T) {
	t.Parallel()
	for limit, want := range map[int]int{1: 1, 12000: 1, 13000: 1, 20000: 3, 258400: 75} {
		ts := settings.Thresholds{Project: []int{55, 65, 75}, TokenCeiling: limit}
		assert.Equal(t, want, ts.ForWindow("", "codex", 258400)[2])
		assert.Equal(t, 75, ts.ForWindow("", "codex", 12000)[2])
	}
}

func TestCeilingPercentBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		limit  int
		window int64
		want   []int
	}{
		{0, 1000000, []int{55, 65, 75}},
		{400000, 0, []int{55, 65, 75}},
		{400000, 258400, []int{55, 65, 75}},
		{400000, 500000, []int{55, 65, 75}},
		{400000, 600000, []int{55, 65, 66}},
		{650000, 1000000, []int{55, 65, 65}},
		{1, 1000000, []int{1, 1, 1}},
		{math.MaxInt / 2, math.MaxInt, []int{49, 49, 49}},
	} {
		ts := settings.Thresholds{Project: []int{55, 65, 75}, TokenCeiling: tc.limit}
		assert.Equal(t, tc.want, ts.ForWindow("", "claude", tc.window), "%d of %d", tc.limit, tc.window)
	}
}

func TestTokenCeilingRefusesNonpositive(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"rotation.token_ceiling", "groups.qa.rotation.token_ceiling"} {
		for _, value := range []string{"0", "-1"} {
			dir := t.TempDir()
			writeFile(t, dir, settings.FileName, "schema_version = 1\ngroups.qa.workers = 1\ngroups.qa.slots = 2\n"+path+" = "+value+"\n", "")
			_, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir})
			require.ErrorIs(t, err, settings.ErrInvalid)
			assert.ErrorContains(t, err, path)
		}
	}
}

// TestRotationsReadEveryLayer: a project's thresholds and each group's merge
// from the defaults, the shared tables, the project's own table and its repo
// file (A46), the boss and a group that sets none have the project's, and a
// team the file does not name has the shared ones.
func TestRotationsReadEveryLayer(t *testing.T) {
	t.Parallel()
	repo, otherRepo, dir := newRepo(t), newRepo(t), t.TempDir()
	writeFile(t, dir, settings.FileName, `schema_version = 1
[rotation]
thresholds = [50, 60, 70]
[groups.coder]
workers = 1
slots = 2
rotation = { thresholds = [45, 55, 65] }
[projects.app]
repo = "REPO"
short = "a"
[projects.app.groups.qa]
workers = 1
slots = 1
[projects.other]
repo = "`+otherRepo+`"
short = "o"
[projects.other.rotation]
thresholds = [30, 40, 50]
`, repo)
	writeFile(t, repo, settings.RepoFileName, `schema_version = 1
[groups.qa.rotation]
thresholds = [70, 80, 90]
`, repo)

	got, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(nil)})
	require.NoError(t, err)
	assert.Empty(t, got.Unread)
	app := got.For("app")
	assert.Equal(t, []int{70, 80, 90}, app.For("qa"), "the repo file's, for its group")
	assert.Equal(t, []int{45, 55, 65}, app.For("coder"), "the shared group's")
	assert.Equal(t, []int{50, 60, 70}, app.For(""), "the boss has the project's")
	assert.Equal(t, []int{50, 60, 70}, app.For("research"), "a group that sets none has the project's")
	other := got.For("other")
	assert.Equal(t, []int{30, 40, 50}, other.For(""), "the project's own table")
	assert.Equal(t, []int{30, 40, 50}, other.For("qa"), "another project's repo file is not this one's")
	assert.Equal(t, []int{50, 60, 70}, got.For("unnamed").For(""), "a team the file does not name has the shared tables'")
	assert.Equal(t, []int{45, 55, 65}, got.For("unnamed").For("coder"))
	assert.Equal(t, []int{50, 60, 70}, app.For("Coder"), "a name is its exact bytes: Coder is not coder")
	assert.Equal(t, []int{50, 60, 70}, app.For("cödërs ★"), "a name no layer sets, however spelled, has the project's")
}

// TestRotationsExpandTheRepo: a repo under ~ is found through HOME, as Load
// finds it, and with no HOME, or a relative repo, its repo file is unread.
func TestRotationsExpandTheRepo(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "r")
	require.NoError(t, os.Mkdir(repo, 0o700))
	writeFile(t, repo, settings.RepoFileName, "schema_version = 1\n[rotation]\nthresholds = [20, 30, 40]\n", "")
	for name, tc := range map[string]struct {
		repo   string
		env    map[string]string
		want   []int
		wantIn string
	}{
		"under HOME":    {repo: "~/r", env: map[string]string{"HOME": home}, want: []int{20, 30, 40}},
		"no HOME":       {repo: "~/r", want: []int{55, 65, 75}, wantIn: "HOME"},
		"an empty HOME": {repo: "~/r", env: map[string]string{"HOME": ""}, want: []int{55, 65, 75}, wantIn: "HOME"},
		"relative":      {repo: "r", env: map[string]string{"HOME": home}, want: []int{55, 65, 75}, wantIn: "not an absolute path"},
	} {
		dir := t.TempDir()
		writeFile(t, dir, settings.FileName, "schema_version = 1\n[projects.app]\nrepo = \""+tc.repo+"\"\nshort = \"ap\"\n", "")
		got, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(tc.env)})
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.For("app").For(""), name)
		if tc.wantIn == "" {
			assert.Empty(t, got.Unread, name)
			continue
		}
		require.Contains(t, got.Unread, "app", name)
		assert.Contains(t, got.Unread["app"].Error(), tc.wantIn, name)
	}
}

// TestRotationsWithoutAFile: no directory, or no file in it, is the defaults
// for every team.
func TestRotationsWithoutAFile(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]string{"no directory": "", "no file": t.TempDir()} {
		got, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(nil)})
		require.NoError(t, err, name)
		assert.Equal(t, []int{55, 65, 75}, got.For("app").For("coder"), name)
		assert.Empty(t, got.Unread, name)
	}
}

// TestRotationsNeedNoBundle: only the repo is resolved, so a repo without
// the Agentisan bundle, which every workforce op refuses (D12), still gives
// its thresholds.
func TestRotationsNeedNoBundle(t *testing.T) {
	t.Parallel()
	repo, dir := t.TempDir(), t.TempDir()
	writeFile(t, dir, settings.FileName, "schema_version = 1\n[projects.app]\nrepo = \"REPO\"\nshort = \"ap\"\n", repo)
	writeFile(t, repo, settings.RepoFileName, "schema_version = 1\n[rotation]\nthresholds = [20, 30, 40]\n", repo)

	got, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(nil)})
	require.NoError(t, err)
	assert.Empty(t, got.Unread)
	assert.Equal(t, []int{20, 30, 40}, got.For("app").For(""))
}

// TestRotationsKeepTheUsersLayers: a repo file that cannot be read costs that
// project its repo file's thresholds alone, never its own table's, and says
// why in Unread; the other projects are read as ever.
func TestRotationsKeepTheUsersLayers(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		// repoFile is the repo file's content; "" writes none.
		repoFile string
		// noRepo points the project at a repo that does not exist.
		noRepo bool
		wantIn string
	}{
		"no repo":                 {noRepo: true, wantIn: "repo"},
		"an empty file":           {repoFile: " ", wantIn: "schema_version is missing"},
		"a key a repo cannot set": {repoFile: "schema_version = 1\nverify = [[\"x\"]]\n", wantIn: "verify"},
		"project token ceiling": {
			repoFile: "schema_version = 1\nrotation.token_ceiling = 400000\n", wantIn: "rotation.token_ceiling",
		},
		"group token ceiling": {
			repoFile: "schema_version = 1\n[groups.qa.rotation]\ntoken_ceiling = 390000\n", wantIn: "groups.qa.rotation.token_ceiling",
		},
		"a file that does not parse": {
			repoFile: "schema_version = 1\n[rotation\n", wantIn: settings.RepoFileName,
		},
		"thresholds that do not check": {
			repoFile: "schema_version = 1\n[rotation]\nthresholds = [90, 80, 70]\n", wantIn: "rotation.thresholds",
		},
		"a group the merge cannot make": {
			repoFile: "schema_version = 1\n[groups.ghost.rotation]\nthresholds = [10, 20, 30]\n", wantIn: "groups.ghost.workers",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, good, dir := t.TempDir(), newRepo(t), t.TempDir()
			if tc.noRepo {
				repo = filepath.Join(repo, "missing")
			}
			if tc.repoFile != "" {
				require.NoError(t, os.WriteFile(filepath.Join(repo, settings.RepoFileName), []byte(tc.repoFile), 0o600))
			}
			writeFile(t, good, settings.RepoFileName, "schema_version = 1\n[rotation]\nthresholds = [20, 30, 40]\n", good)
			writeFile(t, dir, settings.FileName, `schema_version = 1
[projects.app]
repo = "REPO"
short = "a"
[projects.app.rotation]
thresholds = [35, 45, 85]
token_ceiling = 101999
[projects.app.groups.qa]
workers = 1
slots = 2
rotation.thresholds = [11, 35, 80]
[projects.fine]
repo = "`+good+`"
short = "f"
`, repo)

			got, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(nil)})
			require.NoError(t, err)
			require.Contains(t, got.Unread, "app")
			assert.Contains(t, got.Unread["app"].Error(), tc.wantIn)
			assert.Equal(t, []int{35, 45, 85}, got.For("app").For(""), "the project's own table still counts")
			assert.Equal(t, []int{33, 33, 33}, got.For("app").ForWindow("", "claude", 300000))
			assert.Equal(t, []int{11, 33, 33}, got.For("app").ForWindow("qa", "claude", 300000))
			assert.NotContains(t, got.Unread, "fine")
			assert.Equal(t, []int{20, 30, 40}, got.For("fine").For(""))
		})
	}
}

// TestRotationsRefuseABrokenFile: a shared file that does not resolve is an
// error, as for every setting the daemon reads at start.
func TestRotationsRefuseABrokenFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, dir, settings.FileName, "schema_version = 1\n[rotation]\nthresholds = [50, 60]\n", "")

	_, err := settings.Rotations(settings.LoadOptions{ConfigDir: dir, LookupEnv: envOf(nil)})
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Contains(t, err.Error(), "rotation.thresholds")
}
