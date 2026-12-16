package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
)

// defaultNotices is every team's notices with nothing set: told everything,
// one message every 30 s at most, a repeat dropped for 5 min (A44), typed
// (A74).
var defaultNotices = settings.NoticeConfig{Gap: 30 * time.Second, Repeat: 5 * time.Minute, Delivery: settings.DeliveryTyped}

// TestNoticesForTheDaemon: the daemon reads every project's notices once,
// from the shared file alone. They merge as the profile does, so a shared
// [notices] applies to every project unless a
// project's own table says otherwise. A file that does not resolve is its
// error.
func TestNoticesForTheDaemon(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		file    string // "" for no file; "nodir" for no config dir
		want    settings.NoticeSettings
		wantErr error
	}{
		"no config dir": {file: "nodir", want: settings.NoticeSettings{Default: defaultNotices, Projects: map[string]settings.NoticeConfig{}}},
		"no file":       {want: settings.NoticeSettings{Default: defaultNotices, Projects: map[string]settings.NoticeConfig{}}},
		"defaults for a project that sets none": {
			file: "[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n",
			want: settings.NoticeSettings{Default: defaultNotices, Projects: map[string]settings.NoticeConfig{"app": defaultNotices}},
		},
		"shared, then the project's own": {
			file: "[notices]\nskip = [\"turn_ended\"]\ngap = 60\n[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n[projects.web]\nrepo = \"/y\"\nshort = \"w\"\n[projects.web.notices]\nskip = []\nrepeat = 0\n",
			want: settings.NoticeSettings{
				Default: settings.NoticeConfig{Skip: []string{"turn_ended"}, Gap: time.Minute, Repeat: 5 * time.Minute, Delivery: settings.DeliveryTyped},
				Projects: map[string]settings.NoticeConfig{
					"app": {Skip: []string{"turn_ended"}, Gap: time.Minute, Repeat: 5 * time.Minute, Delivery: settings.DeliveryTyped},
					"web": {Skip: []string{}, Gap: time.Minute, Delivery: settings.DeliveryTyped},
				},
			},
		},
		"every kind, and the bounds": {
			file: "[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n[projects.app.notices]\nskip = [\"turn_ended\", \"blocked\", \"unknown\", \"gone\", \"started\", \"ctx_soft\", \"ctx_hard\", \"merged\", \"ci_failed\", \"ci_passed\", \"dirty\", \"approved\"]\ngap = 3600\nrepeat = 86400\n[projects.web]\nrepo = \"/y\"\nshort = \"w\"\nnotices = { gap = 0, repeat = 0 }\n",
			want: settings.NoticeSettings{Default: defaultNotices, Projects: map[string]settings.NoticeConfig{
				"app": {Skip: []string{"turn_ended", "blocked", "unknown", "gone", "started", "ctx_soft", "ctx_hard", "merged", "ci_failed", "ci_passed", "dirty", "approved"}, Gap: time.Hour, Repeat: 24 * time.Hour, Delivery: settings.DeliveryTyped},
				"web": {Delivery: settings.DeliveryTyped},
			}},
		},
		"an unknown kind":     {file: "[notices]\nskip = [\"ctx\"]\n", wantErr: settings.ErrInvalid},
		"the context ceiling": {file: "[notices]\nskip = [\"ctx_hard\", \"ctx_ceiling\"]\n", wantErr: settings.ErrInvalid},
		"a kind in capitals":  {file: "[notices]\nskip = [\"Blocked\"]\n", wantErr: settings.ErrInvalid},
		"an empty kind":       {file: "[notices]\nskip = [\"\"]\n", wantErr: settings.ErrInvalid},
		"a kind twice":        {file: "[notices]\nskip = [\"gone\", \"gone\"]\n", wantErr: settings.ErrInvalid},
		"a full-width kind":   {file: "[notices]\nskip = [\"\uff47\uff4f\uff4e\uff45\"]\n", wantErr: settings.ErrInvalid},
		"a kind with a space": {file: "[notices]\nskip = [\"gone \"]\n", wantErr: settings.ErrInvalid},
		"an option-like kind": {file: "[notices]\nskip = [\"--gone\"]\n", wantErr: settings.ErrInvalid},
		"a gap past int64":    {file: "[notices]\ngap = 9223372036854775808\n", wantErr: settings.ErrInvalid},
		"the largest int64":   {file: "[notices]\nrepeat = 9223372036854775807\n", wantErr: settings.ErrInvalid},
		"skip is no list":     {file: "[notices]\nskip = \"gone\"\n", wantErr: settings.ErrInvalid},
		"a negative gap":      {file: "[notices]\ngap = -1\n", wantErr: settings.ErrInvalid},
		"a gap past an hour":  {file: "[notices]\ngap = 3601\n", wantErr: settings.ErrInvalid},
		"a repeat past a day": {file: "[notices]\nrepeat = 86401\n", wantErr: settings.ErrInvalid},
		"a gap in words":      {file: "[notices]\ngap = \"30s\"\n", wantErr: settings.ErrInvalid},
		"a fractional gap":    {file: "[notices]\ngap = 1.5\n", wantErr: settings.ErrInvalid},
		"an unknown key":      {file: "[notices]\nmute = [\"qa\"]\n", wantErr: settings.ErrUnknownKey},
		"a bad project value": {file: "[projects.app]\nrepo = \"/x\"\nshort = \"ap\"\n[projects.app.notices]\nrepeat = -5\n", wantErr: settings.ErrInvalid},
		"a broken file":       {file: "[notices\n", wantErr: settings.ErrInvalid},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			switch tc.file {
			case "nodir":
				dir = ""
			case "":
			default:
				require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte("schema_version = 1\n"+tc.file), 0o600))
			}
			got, err := settings.Notices(dir)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				if name != "a broken file" && name != "a gap past int64" {
					assert.Contains(t, err.Error(), "notices", "the error names the key")
				}
				if name == "the context ceiling" {
					assert.Contains(t, err.Error(), "always reaches the boss")
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestNoticesResolveWithProvenance: config resolve shows the notices keys
// and the layer each came from, and --set reaches them.
func TestNoticesResolveWithProvenance(t *testing.T) {
	t.Parallel()
	repo, dir := newRepo(t), t.TempDir()
	writeFile(t, dir, settings.FileName, "schema_version = 1\n[notices]\ngap = 10\n[projects.app]\nrepo = \"REPO\"\nshort = \"ap\"\n[projects.app.notices]\nskip = [\"unknown\"]\n", repo)

	got, err := settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app", Set: []string{"notices.repeat=60"}, LookupEnv: envOf(nil)})
	require.NoError(t, err)
	assert.Equal(t, settings.LayerShared, got.Sources["notices.gap"])
	assert.Equal(t, settings.LayerProject, got.Sources["notices.skip"])
	assert.Equal(t, settings.LayerFlag, got.Sources["notices.repeat"])

	_, err = settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app", Set: []string{"notices.gap=-1"}, LookupEnv: envOf(nil)})
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Contains(t, err.Error(), "notices.gap")

	writeFile(t, repo, settings.RepoFileName, "schema_version = 1\n[notices]\ngap = 3600\n", repo)
	_, err = settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app", LookupEnv: envOf(nil)})
	require.ErrorIs(t, err, settings.ErrUnknownKey, "a repo file cannot set notices: the daemon reads no repo file")
	assert.Contains(t, err.Error(), "notices")
}

// TestNoticesDeliveryDefaultsToTyped: with no notices.delivery anywhere,
// every team is typed, as before the board (A74).
func TestNoticesDeliveryDefaultsToTyped(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte("schema_version = 1\n[notices]\ngap = 10\n[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n"), 0o600))
	got, err := settings.Notices(dir)
	require.NoError(t, err)
	assert.Equal(t, settings.DeliveryTyped, got.Default.Delivery, "the default")
	assert.Equal(t, settings.DeliveryTyped, got.Projects["app"].Delivery, "a project that sets none")
}

// TestNoticesDeliveryPerProject: a project's own [projects.<p>.notices]
// sets its delivery over the shared table's, and every other team keeps
// the shared value (A74).
func TestNoticesDeliveryPerProject(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte("schema_version = 1\n[notices]\ndelivery = \"typed\"\n[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n[projects.app.notices]\ndelivery = \"board\"\n[projects.web]\nrepo = \"/y\"\nshort = \"w\"\n"), 0o600))
	got, err := settings.Notices(dir)
	require.NoError(t, err)
	assert.Equal(t, settings.DeliveryBoard, got.Projects["app"].Delivery, "the project's own table")
	assert.Equal(t, settings.DeliveryTyped, got.Projects["web"].Delivery, "a project with no table of its own")
	assert.Equal(t, settings.DeliveryTyped, got.Default.Delivery, "the default")
}

// TestNoticesDeliveryRefusesOtherValues: notices.delivery is typed or
// board, exactly; anything else is refused, naming the key. Each value is
// as the TOML file spells it.
func TestNoticesDeliveryRefusesOtherValues(t *testing.T) {
	t.Parallel()
	for name, v := range map[string]string{
		"Board": `"Board"`, "empty": `""`, "post": `"post"`, "a space": `" typed"`, "a newline": `"board\n"`,
		"option-like": `"--board"`, "full-width": `"\uff42\uff4f\uff41\uff52\uff44"`, "a number": `1`, "a list": `["board"]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte("schema_version = 1\n[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n[projects.app.notices]\ndelivery = "+v+"\n"), 0o600))
			_, err := settings.Notices(dir)
			require.ErrorIs(t, err, settings.ErrInvalid)
			assert.Contains(t, err.Error(), "notices.delivery")
		})
	}
}

// TestRepoFileCannotSetNoticesDelivery: a repo file is committed, and the
// daemon reads none, so notices.delivery in one is refused as an unknown
// key (A46), like every notices key.
func TestRepoFileCannotSetNoticesDelivery(t *testing.T) {
	t.Parallel()
	repo, dir := newRepo(t), t.TempDir()
	writeFile(t, dir, settings.FileName, "schema_version = 1\n[projects.app]\nrepo = \"REPO\"\nshort = \"ap\"\n", repo)
	writeFile(t, repo, settings.RepoFileName, "schema_version = 1\n[notices]\ndelivery = \"board\"\n", repo)
	_, err := settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app", LookupEnv: envOf(nil)})
	require.ErrorIs(t, err, settings.ErrUnknownKey)
	assert.Contains(t, err.Error(), "notices")
}

// writeNotices writes a shared file holding app's project table and toml.
func writeNotices(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte("schema_version = 1\n[projects.app]\nrepo = \"/x\"\nshort = \"a\"\n"+toml), 0o600))
	return dir
}

// TestAttentionTableIsIgnoredWithAWarning: the alert [notices.attention]
// tuned is withdrawn with its code. A file that still holds the table, in the
// shared table or a project's, empty or with any of its seven keys, resolves
// as if it were not there, with one warning naming the table, its layer and
// the file; a typo beside it is refused as any unknown key.
func TestAttentionTableIsIgnoredWithAWarning(t *testing.T) {
	t.Parallel()
	bodies := map[string]string{"empty": ""}
	for _, kv := range []string{"after = 600", "ceiling_after = 120", "every = 300", "max_every = 1200", "alerts = 0", "busy_grace = 1800", `sound = "request"`} {
		bodies[strings.Fields(kv)[0]] = kv + "\n"
	}
	// Its former ranges are not checked: an out-of-range value is ignored too.
	bodies["after below 60"], bodies["alerts negative"], bodies["sound unknown"] = "after = 59\n", "alerts = -1\n", "sound = \"bell\"\n"
	for layer, table := range map[string]string{"shared": "notices.attention", "project": "projects.app.notices.attention"} {
		for name, body := range bodies {
			t.Run(layer+", "+name, func(t *testing.T) {
				t.Parallel()
				dir := writeNotices(t, "["+table+"]\n"+body)
				got, err := settings.Notices(dir)
				require.NoError(t, err)
				assert.Equal(t, settings.NoticeSettings{Default: defaultNotices, Projects: map[string]settings.NoticeConfig{"app": defaultNotices}}, settings.NoticeSettings{Default: got.Default, Projects: got.Projects}, "the table changes nothing")
				require.Len(t, got.Warnings, 1)
				assert.True(t, strings.HasPrefix(got.Warnings[0], table+" ("+layer+", "+filepath.Join(dir, settings.FileName)+")"), got.Warnings[0])
				assert.Contains(t, got.Warnings[0], "does nothing")
			})
		}
	}
	// Only a table of the former keys, with their former types, in a file:
	// any other shape, and a flag, is refused as any unknown key is.
	for name, toml := range map[string]string{
		"a typo beside the table": "[notices.attentoin]\nafter = 600\n",
		"a boolean":               "[notices]\nattention = false\n",
		"an array":                "[notices]\nattention = [1, 2]\n",
		"an array of tables":      "[[notices.attention]]\nafter = 600\n",
		"a project's string":      "[projects.app.notices]\nattention = \"x\"\n",
		"an unknown key inside":   "[notices.attention]\nmisspelled = 42\n",
		"a wrong type inside":     "[notices.attention]\nafter = \"600\"\n",
	} {
		_, err := settings.Notices(writeNotices(t, toml))
		require.ErrorIs(t, err, settings.ErrUnknownKey, name)
	}
	for _, set := range []string{"notices.attention.after=600", "notices.attention.misspelled=42"} {
		_, err := settings.Load(settings.LoadOptions{ConfigDir: writeNotices(t, ""), Set: []string{set}, LookupEnv: envOf(nil)})
		require.ErrorIs(t, err, settings.ErrUnknownKey, set)
	}
}
