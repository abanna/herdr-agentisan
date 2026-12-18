package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Observe the command's descriptor so the edit lands between reads. Neither
// a change before opening nor a change after hashing exercises the guard.
func TestSendFileChangesDuringRead(t *testing.T) {
	const size = 128 << 20
	stamp := time.Unix(1700000000, 0)
	for _, mode := range []string{"restored", "replace"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			brief := func(name string, first byte) string {
				path := filepath.Join(dir, name)
				require.NoError(t, os.WriteFile(path, []byte{first}, 0o600))
				require.NoError(t, os.Truncate(path, size))
				require.NoError(t, os.Chtimes(path, stamp, stamp))
				return path
			}
			path := brief("brief", 0)
			other := brief("other", 1)
			before, err := os.Stat(path)
			require.NoError(t, err)
			e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
			sent := fakeDaemon(t, e, `{"ok":true,"data":{"state":"queued"}}`)
			lookup := e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"})
			var out string
			var sendErr error
			done := make(chan struct{})
			t.Cleanup(func() { <-done })
			go func() {
				defer close(done)
				out, sendErr = runStdin(t, lookup, "", "send", "boss", "--file", path)
			}()

			position := func(fd string) int64 {
				info, _ := os.ReadFile("/proc/self/fdinfo/" + fd)
				var offset int64
				_, _ = fmt.Sscanf(string(info), "pos: %d", &offset)
				return offset
			}
			var reader string
			require.Eventually(t, func() bool {
				entries, _ := os.ReadDir("/proc/self/fd")
				for _, entry := range entries {
					target, _ := os.Readlink("/proc/self/fd/" + entry.Name())
					if target == path {
						reader = entry.Name()
						pos := position(reader)
						return pos >= 1<<20 && pos < size/2
					}
				}
				return false
			}, 3*time.Second, time.Millisecond, "missed the first half of the read")
			if mode == "replace" {
				require.NoError(t, os.Rename(other, path))
			} else {
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				require.NoError(t, err)
				_, first := f.WriteAt([]byte{1}, 0)
				_, last := f.WriteAt([]byte{2}, size-1)
				require.NoError(t, f.Close())
				require.NoError(t, first)
				require.NoError(t, last)
				require.NoError(t, os.Chtimes(path, stamp, stamp))
			}
			pos := position(reader)
			require.Positive(t, pos)
			require.Less(t, pos, int64(size), "edit must finish before the last byte is read")
			<-done
			after, err := os.Stat(path)
			require.NoError(t, err)
			require.Equal(t, before.Size(), after.Size())
			require.Equal(t, before.ModTime(), after.ModTime())
			require.Equal(t, mode == "restored", os.SameFile(before, after))
			if mode == "restored" && before.Sys().(*syscall.Stat_t).Ctim == after.Sys().(*syscall.Stat_t).Ctim {
				t.Skip("filesystem did not advance change time")
			}
			assert.Empty(t, sent, "no reference should reach the daemon")
			require.Error(t, sendErr, out)
			refusal := oneJSONObject(t, out)["error"].(map[string]any)
			assert.Equal(t, "bad_request", refusal["code"])
			assert.Contains(t, refusal["message"], "changed")
		})
	}
}
