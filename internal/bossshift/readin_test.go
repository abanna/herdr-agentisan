package bossshift_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/bossshift"
)

const (
	core = "project: app\nRules à la carte\n"
	note = "project: app\nattempt: a1\nCheck #229\n<!-- end read-in -->"
)

func readInFile(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "source")
	require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
	return file
}

func TestReadInMissing(t *testing.T) {
	t.Parallel()
	absent := filepath.Join(t.TempDir(), "absent")
	for _, tc := range []struct{ rules, progress, first, second string }{
		{"", "", "Rules: missing (not configured)", "Progress: missing (not configured)"},
		{absent, absent, "Rules: missing (file not found)", "Progress: missing (file not found)"},
		{absent, readInFile(t, note), "Rules: missing (file not found)", note},
		{readInFile(t, core), absent, core, "Progress: missing (file not found)"},
	} {
		r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: tc.rules, Progress: tc.progress}
		got, err := r.Format("app", "state\n")
		require.NoError(t, err)
		require.Contains(t, got, tc.first)
		require.Contains(t, got, tc.second)
	}
}

func TestReadInFirstLine(t *testing.T) {
	t.Parallel()
	absent := filepath.Join(t.TempDir(), "gone", "file")
	const rules = "Rules: missing (file not found)"
	const progress = "Progress: missing (file not found)"
	for _, tc := range []struct{ rules, progress, first string }{
		{absent, readInFile(t, note), rules},
		{readInFile(t, core), absent, progress},
		{absent, absent, rules + " | " + progress},
		{"", absent, progress},
		{absent, "", rules},
		{"", "", "state"},
	} {
		r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: tc.rules, Progress: tc.progress}
		got, err := r.Format("app", "state\n")
		require.NoError(t, err)
		first, _, _ := strings.Cut(got, "\n")
		require.Equal(t, tc.first, first)
		require.Contains(t, got, "state\n")
		require.True(t, strings.HasSuffix(got, fmt.Sprintf("total=%05d\n", len(got))))
	}
}

func TestReadInRefusals(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	link, fifo := filepath.Join(dir, "link"), filepath.Join(dir, "fifo")
	require.NoError(t, os.Symlink(readInFile(t, core), link))
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	hard, broken := filepath.Join(dir, "hard"), filepath.Join(dir, "broken")
	require.NoError(t, os.Link(readInFile(t, core), hard))
	require.NoError(t, os.Symlink(filepath.Join(dir, "gone"), broken))
	for name, file := range map[string]string{
		"hard": hard, "dangling": broken, "escape path": "../file", "drive": "C:file",
		"BOM": readInFile(t, "\ufeff"+core), "CRLF": readInFile(t, core+"\r\n"),
		"truncated": readInFile(t, core+"\xe2\x82"),
		"link":      link, "fifo": fifo, "directory": dir, "relative": "source",
		"empty":   readInFile(t, ""),
		"blank":   readInFile(t, "project: app\n \t\n"),
		"wrong":   readInFile(t, "project: apple\nrule\n"),
		"utf8":    readInFile(t, core+"\xff"),
		"escape":  readInFile(t, core+"\x1b[0m"),
		"control": readInFile(t, core+"\u0085"),
		"huge":    readInFile(t, core+strings.Repeat("a", 25001)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: file}
			got, err := r.Format("app", "state\n")
			require.ErrorContains(t, err, "Rules")
			require.Empty(t, got)
		})
	}
	for name, text := range map[string]string{
		"wrong team":     strings.Replace(note, "app", "other", 1),
		"wrong attempt":  strings.Replace(note, "a1", "a12", 1),
		"no end":         strings.Split(note, "<")[0],
		"trailing":       note + "junk\n",
		"inline":         strings.Replace(note, "\n<", "<", 1),
		"bad text":       strings.Replace(note, "Check", "\x00", 1),
		"blank body":     strings.Replace(note, "Check #229", " ", 1),
		"past read cap":  strings.Repeat("a", 25001) + note,
		"missing header": "Check #229\n<!-- end read-in -->",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: readInFile(t, core), Progress: readInFile(t, text)}
			got, err := r.Format("app", "state\n")
			require.ErrorContains(t, err, "Progress")
			require.Empty(t, got)
		})
	}
}

func TestReadInPermissions(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can read files with mode 000")
	}
	for _, parent := range []bool{true, false} {
		path := readInFile(t, core)
		target := path
		if parent {
			target = filepath.Dir(path)
		}
		require.NoError(t, os.Chmod(target, 0))
		t.Cleanup(func() { _ = os.Chmod(target, 0o700) })
		r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: path}
		got, err := r.Format("app", "state\n")
		require.ErrorContains(t, err, "Rules")
		require.Empty(t, got)
	}
}

func TestReadInNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"--help", "café", "cafe\u0301", "CAFE", "api_key", "a b\nc", "\xff"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), name)
			require.NoError(t, os.WriteFile(file, []byte(core), 0o600))
			r := bossshift.ReadIn{Project: "app", Attempt: "a1", Rules: file}
			got, err := r.Format("app", "state\n")
			require.NoError(t, err)
			require.Contains(t, got, core)
		})
	}
}
