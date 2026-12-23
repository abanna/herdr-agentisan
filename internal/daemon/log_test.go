package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
)

// TestLogWriterCap: daemon.log never grows past its cap. The write that would
// cross it first moves the file to daemon.log.1, replacing any older one, so
// at most two files exist: about twice the cap on disk.
func TestLogWriterCap(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		existing int // bytes already in daemon.log
		rotated  bool
		writes   []int
		wantLog  int
		wantOld  int // bytes in daemon.log.1; -1 means absent
	}{
		"under the cap":                    {writes: []int{40, 50}, wantLog: 90, wantOld: -1},
		"exactly the cap fits":             {writes: []int{60, 40}, wantLog: 100, wantOld: -1},
		"one byte past the cap rotates":    {writes: []int{60, 41}, wantLog: 41, wantOld: 60},
		"rotation replaces daemon.log.1":   {rotated: true, writes: []int{90, 20}, wantLog: 20, wantOld: 90},
		"an existing log counts toward it": {existing: 95, writes: []int{10}, wantLog: 10, wantOld: 95},
		"one write larger than the cap":    {writes: []int{10, 150}, wantLog: 150, wantOld: 10},
		"an empty write":                   {writes: []int{0}, wantLog: 0, wantOld: -1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "daemon.log")
			if tc.existing > 0 {
				require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("e", tc.existing)), 0o600))
			}
			if tc.rotated {
				require.NoError(t, os.WriteFile(path+".1", []byte("older"), 0o600))
			}
			w, err := daemon.NewLogWriter(path, 100)
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close() })

			for _, n := range tc.writes {
				got, err := w.Write([]byte(strings.Repeat("x", n)))
				require.NoError(t, err)
				assert.Equal(t, n, got)
			}

			st, err := os.Stat(path)
			require.NoError(t, err)
			assert.EqualValues(t, tc.wantLog, st.Size())
			assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
			old, err := os.Stat(path + ".1")
			if tc.wantOld < 0 {
				assert.True(t, os.IsNotExist(err), "no rotation expected")
				return
			}
			require.NoError(t, err)
			assert.EqualValues(t, tc.wantOld, old.Size())
		})
	}
}

// TestLogWriterConcurrentWrites: the daemon logs from several goroutines.
// Every line arrives whole, and with room for exactly one rotation none is
// lost.
func TestLogWriterConcurrentWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.log")
	w, err := daemon.NewLogWriter(path, 3000)
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })

	const n, line = 200, "0123456789abcdefghi\n" // 20 bytes, 4000 in all
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, err := w.Write([]byte(line))
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	require.NoError(t, w.Close())

	cur, err := os.ReadFile(path)
	require.NoError(t, err)
	old, err := os.ReadFile(path + ".1")
	require.NoError(t, err)
	assert.Equal(t, n, strings.Count(string(cur), line)+strings.Count(string(old), line), "every line arrives whole")
	assert.Equal(t, n*len(line), len(cur)+len(old), "nothing else is written")
	assert.LessOrEqual(t, len(cur), 3000)
	assert.LessOrEqual(t, len(old), 3000)
}

// TestLogWriterOutlivesAFailedRotation: a rotation that fails costs only the
// writes made while its cause lasts. Once that is gone the log goes on, in a
// fresh daemon.log. Not parallel: noNewFiles is process-wide.
func TestLogWriterOutlivesAFailedRotation(t *testing.T) {
	tests := map[string]struct {
		// spoil breaks the next rotation and returns what mends it.
		spoil func(t *testing.T, path string) (mend func())
		fails bool // the write that rotates fails
		old   bool // the first line is in daemon.log.1 in the end
	}{
		"it cannot move the file": {fails: true, old: true, spoil: func(t *testing.T, path string) func() {
			require.NoError(t, os.MkdirAll(filepath.Join(path+".1", "in-the-way"), 0o700))
			return func() { require.NoError(t, os.RemoveAll(path+".1")) }
		}},
		"it moves the file and cannot open a new one": {fails: true, old: true, spoil: func(t *testing.T, _ string) func() {
			return noNewFiles(t)
		}},
		"the file was removed by hand": {spoil: func(t *testing.T, path string) func() {
			require.NoError(t, os.Remove(path))
			return func() {}
		}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.log")
			w, err := daemon.NewLogWriter(path, 100)
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close() })
			first := strings.Repeat("x", 90)
			_, err = w.Write([]byte(first))
			require.NoError(t, err)

			mend := tc.spoil(t, path)
			for range 2 {
				_, err = w.Write([]byte(strings.Repeat("y", 20)))
				if tc.fails {
					require.ErrorIs(t, err, daemon.ErrLog)
				} else {
					require.NoError(t, err)
				}
			}
			mend()

			const back = "logging again, past the cap\n"
			_, err = w.Write([]byte(back))
			require.NoError(t, err, "the cause is gone, and the log is still dead")
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.True(t, strings.HasSuffix(string(got), back), "daemon.log holds the new line: %q", got)
			if tc.old {
				old, err := os.ReadFile(path + ".1")
				require.NoError(t, err)
				assert.Equal(t, first, string(old), "daemon.log.1 holds what was logged before")
			}
		})
	}
}

// A small write fits in the old file, but after rename that file is the
// archive. Leave it intact even while reopening the active log still fails.
func TestShortWriteAfterFailedReopen(t *testing.T) {
	for name, replacement := range map[string]string{
		"still missing":     "",
		"already recreated": "another line\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.log")
			w, err := daemon.NewLogWriter(path, 100)
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close() })
			first := strings.Repeat("x", 70)
			_, err = w.Write([]byte(first))
			require.NoError(t, err)

			allow := noNewFiles(t)
			_, rotateErr := w.Write([]byte(strings.Repeat("y", 40)))
			const short = "new line\n"
			n, writeErr := w.Write([]byte(short))
			allow()
			require.ErrorIs(t, rotateErr, daemon.ErrLog)
			assert.ErrorIs(t, writeErr, daemon.ErrLog)
			assert.Zero(t, n)

			if replacement != "" {
				require.NoError(t, os.WriteFile(path, []byte(replacement), 0o600))
			}
			n, err = w.Write([]byte(short))
			assert.NoError(t, err)
			assert.Equal(t, len(short), n)
			old, err := os.ReadFile(path + ".1")
			assert.NoError(t, err)
			assert.Equal(t, first, string(old))
			active, err := os.ReadFile(path)
			assert.NoError(t, err)
			assert.Equal(t, replacement+short, string(active))
		})
	}
}

// A replacement can appear while reopening is blocked. Refuse a write
// that would exceed its cap without moving or changing either file.
func TestReopenChecksReplacementCapacity(t *testing.T) {
	for name, size := range map[string]int{"one byte left": 99, "full": 100} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.log")
			w, err := daemon.NewLogWriter(path, 100)
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close() })
			first := strings.Repeat("x", 70)
			_, err = w.Write([]byte(first))
			require.NoError(t, err)

			allow := noNewFiles(t)
			_, err = w.Write([]byte(strings.Repeat("y", 40)))
			allow()
			require.ErrorIs(t, err, daemon.ErrLog)

			replacement := strings.Repeat("z", size)
			require.NoError(t, os.WriteFile(path, []byte(replacement), 0o600))
			n, err := w.Write([]byte("ab"))
			assert.ErrorIs(t, err, daemon.ErrLog)
			assert.Zero(t, n)
			active, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, replacement, string(active))

			if size == 100 {
				require.NoError(t, os.Truncate(path, 99))
			}
			n, err = w.Write([]byte("a"))
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			active, err = os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, replacement[:99]+"a", string(active))
			old, err := os.ReadFile(path + ".1")
			require.NoError(t, err)
			assert.Equal(t, first, string(old))
		})
	}
}

func TestLogWriterOpenFailures(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T) string{
		"directory missing": func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent", "daemon.log") },
		"path is a directory": func(t *testing.T) string {
			p := filepath.Join(t.TempDir(), "d")
			require.NoError(t, os.Mkdir(p, 0o700))
			return p
		},
		"directory not writable": func(t *testing.T) string {
			d := t.TempDir()
			require.NoError(t, os.Chmod(d, 0o500))
			t.Cleanup(func() { _ = os.Chmod(d, 0o700) })
			return filepath.Join(d, "daemon.log")
		},
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "directory not writable" && os.Geteuid() == 0 {
				t.Skip("root writes anywhere")
			}
			_, err := daemon.NewLogWriter(path(t), 100)
			require.ErrorIs(t, err, daemon.ErrLog)
		})
	}
}
