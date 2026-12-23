package workforce_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestSendFileReferenceIsVerifiable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.MkdirAll("real/sub", 0o700))
	require.NoError(t, os.Symlink("real/sub", "link"))
	const name = "-brief \"é\",.md"
	path := filepath.Join(dir, "real", name)
	for _, data := range [][]byte{nil, bytes.Repeat([]byte{0, 255, 42}, 1<<20)} {
		require.NoError(t, os.WriteFile(path, data, 0o600))
		body, err := workforce.FileReference("link/../" + name)
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf(`File {"path":%q,"bytes":%d,"sha256":"%x"}`, path, len(data), sha256.Sum256(data)), body)
	}
	require.NoError(t, os.Symlink(path, name))
	body, err := workforce.FileReference(name)
	require.NoError(t, err)
	assert.Contains(t, body, "real/")
}

func TestSendFileFromSymlinkedWorkingDirectory(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	real := filepath.Join(dir, "shared", "project")
	alias := filepath.Join(dir, "alias")
	require.NoError(t, os.MkdirAll(real, 0o700))
	require.NoError(t, os.Symlink(real, alias))
	t.Chdir(alias)
	for _, name := range []string{"brief", "../brief"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(real, name)
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			body, err := workforce.FileReference(name)
			require.NoError(t, err)
			assert.Equal(t, fmt.Sprintf(`File {"path":%q,"bytes":0,"sha256":"%x"}`, path, sha256.Sum256(nil)), body)
		})
	}
}

func TestSendFileRefusesNonRegularInputWithoutBlocking(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	done := make(chan error, 1)
	go func() {
		_, err := workforce.FileReference(fifo)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, workforce.ErrBadRequest)
	case <-time.After(2 * time.Second):
		t.Fatal("blocked opening FIFO without a writer")
	}
	for _, name := range []string{"bad\n", "bad\xff", "bad\u0085"} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("PRIVATE"), 0o600))
		_, err := workforce.FileReference(path)
		require.ErrorIs(t, err, workforce.ErrBadRequest)
		assert.NotContains(t, err.Error(), "PRIVATE")
	}
	for _, path := range []string{dir, filepath.Join(dir, "missing")} {
		_, err := workforce.FileReference(path)
		require.ErrorIs(t, err, workforce.ErrBadRequest)
	}
}

func TestSendFileRefusesOversizeReference(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), strings.Repeat(strings.Repeat("&", 200)+"/", 8))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "brief")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := workforce.FileReference(path)
	require.ErrorContains(t, err, "shorter")
}

func TestSendFileRefusesChangesWhileHashing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "changing")
	require.NoError(t, os.WriteFile(path, make([]byte, 4<<20), 0o600))
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for i := int64(1); ; i++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
				if err := os.Chtimes(path, time.Time{}, time.Unix(i, 0)); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		assert.NoError(t, <-done)
	})
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		body, err := workforce.FileReference(path)
		assert.ErrorContains(c, err, "changed")
		assert.Empty(c, body)
	}, 3*time.Second, 10*time.Millisecond)
}
