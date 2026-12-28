package report_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/abanna/herdr-agentisan/internal/report"
)

// Hold the queue's files as a report just entering does, start reports in a
// known order, then let go. A report that retries for its place can be passed
// there by a later one, and then writes last with the higher seq (#314).
func TestTurnOrderBusyEntrance(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, claudeStop("item: first")))
	paths, err := filepath.Glob(p.SocketPath + ".*")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	var held []*os.File
	for _, path := range paths {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })
		require.NoError(t, unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB))
		require.NoError(t, unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_RDLCK}))
		held = append(held, f)
	}

	const reports = 6
	done := make(chan error, reports)
	want := []string{"first"}
	for i := range reports {
		item := fmt.Sprintf("item-%d", i)
		want = append(want, item)
		r, w := io.Pipe()
		at := make(chan struct{})
		go func() {
			_, err := report.Turn(t.Context(), p.client, p.Pane, r)
			_ = r.Close()
			done <- err
		}()
		go func() {
			_, _ = io.WriteString(w, claudeStop("item: "+item))
			close(at)
			_ = w.Close()
		}()
		select {
		case <-at:
		case <-time.After(50 * time.Millisecond):
			t.Errorf("%s started, but has no place in the queue", item)
		}
	}
	for _, f := range held {
		require.NoError(t, f.Close())
	}
	for range reports {
		require.NoError(t, <-done)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var got []string
	for _, w := range p.writes {
		got = append(got, w.Tokens["item"])
	}
	assert.Equal(t, want, got, "written in the order they started")
	assert.Equal(t, want[reports], p.tokens["item"], "the report that started last wins")
}

// The byte a report adds shows later ones that it is ahead of them, so its
// lock must be there as soon as the byte is.
func TestTurnOrderPlaceIsHeldAtOnce(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, ""))
	paths, err := filepath.Glob(p.SocketPath + ".*")
	require.NoError(t, err)
	require.Len(t, paths, 1)
	queue, err := os.OpenFile(paths[0], os.O_RDWR, 0)
	require.NoError(t, err)
	defer queue.Close() //nolint:errcheck // A test's read of the queue.
	for place := int64(2); place < 300; place++ {
		r, w := io.Pipe()
		done := make(chan error, 1)
		go func() { _, err := report.Turn(t.Context(), p.client, p.Pane, r); done <- err }()
		var st unix.Stat_t
		for start := time.Now(); st.Size < place && time.Since(start) < 3*time.Second; {
			require.NoError(t, unix.Fstat(int(queue.Fd()), &st))
		}
		ahead := unix.Flock_t{Type: unix.F_WRLCK, Len: place + 1}
		require.NoError(t, unix.FcntlFlock(queue.Fd(), unix.F_OFD_GETLK, &ahead))
		require.NoError(t, w.Close())
		require.Error(t, <-done, "no payload")
		require.Equal(t, place, st.Size, "one byte per report")
		require.NotEqual(t, int16(unix.F_UNLCK), ahead.Type, "place %d is not held", place)
	}
}

// A file that is not the queue's own must be refused before anything is
// written to it: a hard link's other name would change with it, and a full
// FIFO holds the write for as long as nobody reads it.
func TestTurnOrderForeignFile(t *testing.T) {
	t.Parallel()
	for kind, plant := range map[string]func(t *testing.T, path string) (check func()){
		"hard link": func(t *testing.T, path string) func() {
			t.Helper()
			other := t.TempDir() + "/other"
			require.NoError(t, os.WriteFile(other, []byte("untouched"), 0o600))
			require.NoError(t, os.Link(other, path))
			return func() {
				got, err := os.ReadFile(other)
				require.NoError(t, err)
				assert.Equal(t, "untouched", string(got))
			}
		},
		"full fifo": func(t *testing.T, path string) func() {
			t.Helper()
			require.NoError(t, unix.Mkfifo(path, 0o600))
			fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0)
			require.NoError(t, err)
			t.Cleanup(func() { _ = unix.Close(fd) })
			size, err := unix.FcntlInt(uintptr(fd), unix.F_GETPIPE_SZ, 0)
			require.NoError(t, err)
			n, err := unix.Write(fd, make([]byte, size))
			require.NoError(t, err)
			require.Equal(t, size, n)
			return func() {
				got, err := unix.IoctlGetInt(fd, unix.TIOCINQ)
				require.NoError(t, err)
				assert.Equal(t, size, got, "bytes in the FIFO")
			}
		},
	} {
		for name, payload := range map[string]string{"stage": "", "turn": claudeStop("item: C"), "silent turn": claudeStop("nothing stated")} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				t.Parallel()
				p := startOrderPane(t, nil)
				check := plant(t, fmt.Sprintf("%s.%x", p.SocketPath, sha256.Sum256([]byte(p.PaneID))))
				select {
				case err := <-asyncReport(t.Context(), p.Pane, p.client, payload):
					if name == "silent turn" {
						require.ErrorIs(t, err, report.ErrNothingStated)
					} else {
						require.ErrorIs(t, err, os.ErrInvalid)
					}
				case <-time.After(2 * time.Second):
					t.Error("the report is held up by the file")
				}
				check()
				p.mu.Lock()
				defer p.mu.Unlock()
				assert.Empty(t, p.writes)
			})
		}
	}
}

// Whichever step fails, the report says why and writes nothing. Not parallel:
// it replaces the calls for the whole package.
func TestTurnOrderFailures(t *testing.T) { //nolint:paralleltest // It replaces package variables.
	// become puts another file behind the queue's descriptor, whose own
	// failure the next step then meets.
	become := func(fd uintptr, with *os.File) error {
		return unix.Dup3(int(with.Fd()), int(fd), unix.O_CLOEXEC) //nolint:wrapcheck // The test compares the cause.
	}
	for step, want := range map[string]error{
		"open": os.ErrNotExist, "lock": unix.EIO, "write": unix.ENOSPC, "seek": unix.ESPIPE,
		"unlock": unix.EIO, "query": unix.EIO, "clock": unix.EIO,
	} {
		for name, payload := range map[string]string{"stage": "", "turn": claudeStop("item: C")} {
			t.Run(step+"/"+name, func(t *testing.T) {
				p := startOrderPane(t, nil)
				if step == "open" {
					p.SocketPath = t.TempDir() + "/absent/socket"
				}
				full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
				require.NoError(t, err)
				defer full.Close() //nolint:errcheck // Nothing was written.
				r, w, err := os.Pipe()
				require.NoError(t, err)
				defer r.Close() //nolint:errcheck // Read by nobody.
				defer w.Close() //nolint:errcheck // Read by nobody.
				defer report.SetQueueCalls(func(fd uintptr, cmd int, lk *unix.Flock_t) error {
					at := map[int16]string{unix.F_RDLCK: "lock", unix.F_UNLCK: "unlock", unix.F_WRLCK: "query"}[lk.Type]
					if at == step {
						return unix.EIO
					}
					if err := unix.FcntlFlock(fd, cmd, lk); err != nil {
						return err //nolint:wrapcheck // Stands in for the call itself.
					}
					switch {
					case at == "lock" && step == "write":
						return become(fd, full)
					case at == "lock" && step == "seek":
						return become(fd, w)
					}
					return nil
				}, func(id int32, now *unix.Timespec) error {
					if step == "clock" {
						return unix.EIO
					}
					return unix.ClockGettime(id, now) //nolint:wrapcheck // The call itself.
				})()
				require.ErrorIs(t, <-asyncReport(t.Context(), p.Pane, p.client, payload), want)
				p.mu.Lock()
				defer p.mu.Unlock()
				assert.Empty(t, p.writes)
			})
		}
	}
}
