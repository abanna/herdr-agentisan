package daemon_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // the driver the store registers, for read-only looks at state.db

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/store"
)

func paths(t *testing.T, stateDir string, h *fakeHerdr) daemon.Paths {
	t.Helper()
	p, err := daemon.PathsFor(stateDir, h.path)
	require.NoError(t, err)
	return p
}

// query runs a read-only query on the daemon's state.db the way a person with
// sqlite3 would (A1), and returns the first column of every row.
func query(t *testing.T, path, q string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck // read-only test connection
	rows, err := db.QueryContext(t.Context(), q)
	if err != nil {
		return nil // not created yet
	}
	defer rows.Close() //nolint:errcheck // read-only test query
	out := []string{}
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

// focusIs waits until the daemon's focus history, newest first, is want. It
// waits for progress, not for a total time: every row is its own transaction,
// whose wait for a lock store.BusyTimeout bounds but whose fsync nothing does,
// and on a busy disk forty of them take longer than any fixed window. It
// fails once the history has not changed for ready.
func focusIs(t *testing.T, stateDir string, h *fakeHerdr, want ...string) {
	t.Helper()
	db := paths(t, stateDir, h).DB
	var got, seen []string
	progress := time.Now()
	for {
		got = query(t, db, "SELECT pane_id FROM focus ORDER BY seq DESC")
		if assert.ObjectsAreEqual(want, got) {
			return
		}
		if !assert.ObjectsAreEqual(seen, got) {
			seen, progress = got, time.Now()
		}
		if time.Since(progress) > ready {
			t.Fatalf("focus history is %q, want %q; unchanged for %v", got, want, ready)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func panes(from, to int) []string {
	var out []string
	for i := to; i >= from; i-- {
		out = append(out, fmt.Sprintf("w1:p%d", i))
	}
	return out
}

// TestRunRecordsFocusEvents is D3's focus collection: the daemon subscribes
// to pane.focused, records the pane focused when it starts, then every focus
// event, and the history keeps the newest 32. Its daemon migrates a fresh
// state.db (runFresh), as outside the tests, and makes it the owner's only.
func TestRunRecordsFocusEvents(t *testing.T) {
	t.Parallel()
	h := newHerdr(t, 22)
	h.focus("w1:p0")
	dir := shortDir(t)
	runFresh(t, opts(t, dir, h)).healthy(t, dir, h)

	s := h.nextStream(t)
	focusIs(t, dir, h, "w1:p0")
	for i := 1; i <= 40; i++ {
		s.lines <- herdrtest.PaneFocused(fmt.Sprintf("w1:p%d", i), "w1")
	}
	focusIs(t, dir, h, panes(9, 40)...)

	info := healthy(t, dir, h)
	assert.Equal(t, store.FocusCap, info.FocusRows)
	assert.Equal(t, store.SchemaVersion(), info.StoreVersion)
	assert.Equal(t, 1, h.subscribes())
	for _, r := range h.srv.Requests() {
		if r.Method == "events.subscribe" {
			assert.JSONEq(t, `{"subscriptions":[{"type":"pane.focused"}]}`, string(r.Params))
		}
	}
	st, err := os.Stat(paths(t, dir, h).DB)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "state.db is the owner's only")
}

// TestRunResyncsWhenTheSubscriptionEnds is A3 and A11: when herdr drops
// events (events_lost) or the subscription's connection drops while the
// server is unchanged, the daemon resubscribes and records the pane focused
// now, since focus may have moved while it was not listening.
func TestRunResyncsWhenTheSubscriptionEnds(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]func(*stream){
		"events lost": func(s *stream) {
			s.lines <- herdrtest.EventsLost(s.id)
			close(s.lines)
		},
		"connection dropped": func(s *stream) { close(s.lines) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHerdr(t, 22)
			h.focus("w1:p0")
			dir := shortDir(t)
			r := serving(t, opts(t, dir, h), h)

			first := h.nextStream(t)
			focusIs(t, dir, h, "w1:p0")
			first.lines <- herdrtest.PaneFocused("w1:p1", "w1")
			focusIs(t, dir, h, "w1:p1", "w1:p0")

			h.focus("w2:p7") // focus moves while no event reaches the daemon
			end(first)
			second := h.nextStream(t)
			focusIs(t, dir, h, "w2:p7", "w1:p1", "w1:p0")
			second.lines <- herdrtest.PaneFocused("w2:p8", "w2")
			focusIs(t, dir, h, "w2:p8", "w2:p7", "w1:p1", "w1:p0")

			assert.Equal(t, 2, h.subscribes())
			assert.True(t, r.alive(), "losing the subscription does not stop the daemon")
		})
	}
}

// TestRunFollowsFocusWhenTheSnapshotFails: a pane.list that fails costs the
// snapshot row, not the subscription.
func TestRunFollowsFocusWhenTheSnapshotFails(t *testing.T) {
	t.Parallel()
	h := newHerdr(t, 22)
	h.mu.Lock()
	h.listErr = true
	h.mu.Unlock()
	dir := shortDir(t)
	serving(t, opts(t, dir, h), h)

	s := h.nextStream(t)
	s.lines <- herdrtest.PaneFocused("w1:p1", "w1")
	focusIs(t, dir, h, "w1:p1")
}

// TestFocusFollowsOnlyItsOwnServer: when its herdr server is replaced, focus
// collection stops rather than subscribing to the new server, which the next
// daemon belongs to, even before the daemon's poll notices and exits.
func TestFocusFollowsOnlyItsOwnServer(t *testing.T) {
	t.Parallel()

	t.Run("before the poll notices", func(t *testing.T) {
		t.Parallel()
		h := newHerdr(t, 22)
		dir := shortDir(t)
		o := opts(t, dir, h)
		o.Poll = time.Hour // the poll never runs: only the collector can react
		r := serving(t, o, h)
		h.nextStream(t)

		h.restart()
		time.Sleep(time.Second) // several backoffs' worth
		assert.Zero(t, h.subscribes(), "the collector never subscribed to the server that replaced its own")
		assert.True(t, r.alive())
	})
	t.Run("the daemon exits", func(t *testing.T) {
		t.Parallel()
		h := newHerdr(t, 22)
		dir := shortDir(t)
		r := serving(t, opts(t, dir, h), h)
		h.nextStream(t)

		h.restart()
		require.ErrorIs(t, r.wait(t, ready), daemon.ErrHerdrGone)
		assert.Zero(t, h.subscribes())
	})
}

// TestFocusIgnoresAServerReplacedWhileSubscribing is DB6's check-to-use race,
// landed deterministically: herdr's socket is replaced while the daemon's
// subscribe is in flight, after its identity check and before the ack. The
// subscription made across the swap is dropped unread: neither the event it
// streams nor the replacement's focused pane ever reaches state.db, and the
// replacement, which the next daemon belongs to, is never asked anything.
func TestFocusIgnoresAServerReplacedWhileSubscribing(t *testing.T) {
	t.Parallel()
	h := &fakeHerdr{t: t, path: filepath.Join(herdrDir(t), "h.sock"), streams: make(chan *stream, 64)}
	h.focus("w1:p0")
	normal := h.serve(22)
	swap, swapped := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(swapped) })
	var first sync.Once
	h.h = func(r herdrtest.Request) herdrtest.Reply {
		if r.Method != "events.subscribe" {
			return normal(r)
		}
		first.Do(func() {
			close(swap)
			<-swapped
		})
		lines := make(chan []byte, 1)
		lines <- herdrtest.PaneFocused("w9:streamed", "w9")
		return herdrtest.Reply{Result: herdrtest.SubscriptionStarted(), Stream: lines}
	}
	h.srv = herdrtest.StartAt(t, h.path, h.h)
	dir := shortDir(t)
	o := opts(t, dir, h)
	o.Poll = time.Hour // the poll never runs: only the collector can react
	r := serving(t, o, h)
	t.Cleanup(release)

	select {
	case <-swap:
	case <-time.After(ready):
		t.Fatal("the daemon did not subscribe")
	}
	require.NoError(t, os.Remove(h.path))
	replacement := &fakeHerdr{t: t, path: h.path, streams: make(chan *stream, 64)}
	replacement.focus("w2:replacement")
	replacement.h = replacement.serve(22)
	replacement.srv = herdrtest.StartAt(t, replacement.path, replacement.h)
	release()

	time.Sleep(time.Second)
	assert.Empty(t, query(t, paths(t, dir, h).DB, "SELECT pane_id FROM focus"),
		"nothing from a subscription made across the swap is recorded")
	assert.Empty(t, replacement.srv.Requests(), "the replacement is never asked for its panes or its events")
	assert.True(t, r.alive(), "the collector stops; Run's poll ends the daemon")
}

// TestFocusIgnoresAPaneListAnsweredAcrossASwap is DB6's check-to-use race on
// the snapshot: pane.list is a connection of its own, dialled after the
// subscription's identity check, so herdr's socket can be replaced while it
// is answered. The answer is then not recorded, nor anything after it, since
// it may have come from the replacement. Both snapshots are checked: the
// first, and the resync after events_lost.
func TestFocusIgnoresAPaneListAnsweredAcrossASwap(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		swapAt int      // the pane.list call that is answered across the swap
		before []string // the rows legitimately recorded before it
	}{
		"the first snapshot":           {swapAt: 1, before: []string{}},
		"the resync after events_lost": {swapAt: 2, before: []string{"w1:listed"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &fakeHerdr{t: t, path: filepath.Join(herdrDir(t), "h.sock"), streams: make(chan *stream, 64)}
			h.focus("w1:listed")
			normal := h.serve(22)
			swap, swapped := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(swapped) })
			var lists atomic.Int32
			h.h = func(r herdrtest.Request) herdrtest.Reply {
				if r.Method == "pane.list" && int(lists.Add(1)) == tc.swapAt {
					h.focus("w1:across")
					close(swap)
					<-swapped
				}
				return normal(r)
			}
			h.srv = herdrtest.StartAt(t, h.path, h.h)
			dir := shortDir(t)
			o := opts(t, dir, h)
			o.Poll = time.Hour // the poll never runs: only the collector can react
			r := serving(t, o, h)
			t.Cleanup(release)

			s := h.nextStream(t)
			if tc.swapAt == 2 {
				focusIs(t, dir, h, "w1:listed")
				s.lines <- herdrtest.EventsLost(s.id)
				close(s.lines)
				s = h.nextStream(t)
			}
			select {
			case <-swap:
			case <-time.After(ready):
				t.Fatal("the daemon did not read the focused pane")
			}
			require.NoError(t, os.Remove(h.path))
			replacement := &fakeHerdr{t: t, path: h.path, streams: make(chan *stream, 64)}
			replacement.focus("w2:replacement")
			replacement.h = replacement.serve(22)
			replacement.srv = herdrtest.StartAt(t, replacement.path, replacement.h)
			release()
			s.lines <- herdrtest.PaneFocused("w9:after", "w9") // on the original's open stream

			time.Sleep(time.Second)
			assert.Equal(t, tc.before, query(t, paths(t, dir, h).DB, "SELECT pane_id FROM focus ORDER BY seq DESC"),
				"nothing answered across the swap, or after it, is recorded")
			assert.Empty(t, replacement.srv.Requests(), "the replacement is never asked anything")
			assert.True(t, r.alive(), "the collector stops; Run's poll ends the daemon")
		})
	}
}

// TestFocusNeverDialsAReplacement is A3 on the collector's own dials: herdr's
// socket is replaced while the daemon's startup ping is answered, before the
// collector has dialled anything, so its first subscribe dials the
// replacement. It finds so once connected and before it sends anything, and
// stops as it does for any replaced server: the replacement, which the next
// daemon belongs to, receives no request at all, and nothing is recorded.
func TestFocusNeverDialsAReplacement(t *testing.T) {
	t.Parallel()
	h := &fakeHerdr{t: t, path: filepath.Join(herdrDir(t), "h.sock"), streams: make(chan *stream, 64)}
	h.focus("w1:p0")
	normal := h.serve(22)
	swap, swapped := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(swapped) })
	var first sync.Once
	h.h = func(r herdrtest.Request) herdrtest.Reply {
		if r.Method == "ping" {
			first.Do(func() {
				close(swap)
				<-swapped
			})
		}
		return normal(r)
	}
	h.srv = herdrtest.StartAt(t, h.path, h.h)
	dir := shortDir(t)
	var logs lockedLog
	o := opts(t, dir, h)
	o.Poll = time.Hour // the poll never runs: only the collector can react
	o.Logger = zerolog.New(&logs)
	r := run(t, o)
	t.Cleanup(release)

	select {
	case <-swap:
	case <-time.After(ready):
		t.Fatal("the daemon did not ping herdr")
	}
	require.NoError(t, os.Remove(h.path))
	replacement := &fakeHerdr{t: t, path: h.path, streams: make(chan *stream, 64)}
	replacement.focus("w2:replacement")
	replacement.h = replacement.serve(22)
	replacement.srv = herdrtest.StartAt(t, replacement.path, replacement.h)
	release()
	// The swap held its start's ping; the rest of its start comes first, then
	// the collector's stop, each within ready (QA #77, F-5).
	r.healthy(t, dir, h)

	// Only the stop for a replaced server (ErrHerdrGone) logs this: a refusal
	// that lost its sentinel would stop the collector at its next identity
	// check instead, with another message.
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "the daemon's herdr server was replaced") },
		ready, 10*time.Millisecond, "the collector did not stop as for a replaced server")
	replacement.srv.Settle(t)
	assert.Empty(t, replacement.srv.Requests(), "the replacement is never asked for its events or its panes")
	assert.Empty(t, query(t, paths(t, dir, h).DB, "SELECT pane_id FROM focus"), "nothing is recorded")
	assert.True(t, r.alive(), "the collector stops; Run's poll ends the daemon")
}

// TestFocusSnapshotNeverDialsAReplacement: the collector's pane.list goes
// through its own client too. On its own server the snapshot records the
// focused pane. On a socket that names a replacement, one as willing to
// answer, it sends nothing at all and records nothing, and it stops
// collection (ErrHerdrGone) rather than costing only the snapshot, as a
// pane.list that fails any other way does, such as one with no server to
// dial.
func TestFocusSnapshotNeverDialsAReplacement(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change   func(h *fakeHerdr) // what becomes of the server before the snapshot
		err      error
		requests []string // the methods the server at the path receives
		recorded []string
	}{
		"its own server": {change: func(*fakeHerdr) {}, requests: []string{"pane.list"}, recorded: []string{"w1:p0"}},
		"its own server, nothing focused": {
			change: func(h *fakeHerdr) { h.focus("") }, requests: []string{"pane.list"}, recorded: []string{},
		},
		// A new socket at the same path: the next daemon's server.
		"a replacement":    {change: (*fakeHerdr).restart, err: daemon.ErrHerdrGone, recorded: []string{}},
		"no server at all": {change: (*fakeHerdr).stop, recorded: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHerdr(t, 22)
			h.focus("w1:p0")
			ident := mustIdentity(t, h.path)
			tc.change(h)
			st, err := store.Open(t.Context(), filepath.Join(shortDir(t), "state.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })

			err = daemon.FocusSnapshotOver(t.Context(), h.path, ident, st)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			h.srv.Settle(t)
			var methods []string
			for _, r := range h.srv.Requests() {
				methods = append(methods, r.Method)
			}
			assert.Equal(t, tc.requests, methods)
			rows, err := st.RecentFocus(t.Context(), store.FocusCap)
			require.NoError(t, err)
			recorded := []string{}
			for _, row := range rows {
				recorded = append(recorded, row.PaneID)
			}
			assert.Equal(t, tc.recorded, recorded)
		})
	}
}

// TestFocusDialGuardClasses: the check the daemon's client, the focus
// collector's included, runs on every connection passes only while the socket path still names the socket the
// daemon's server bound, directly or through a symlink, and fails with
// ErrHerdrGone for whatever else the path names by the time it dials.
func TestFocusDialGuardClasses(t *testing.T) {
	t.Parallel()
	bind := func(t *testing.T, path string) {
		t.Helper()
		ln, err := net.Listen("unix", path)
		require.NoError(t, err)
		ln.(*net.UnixListener).SetUnlinkOnClose(false)
		require.NoError(t, ln.Close())
	}

	for name, tc := range map[string]struct {
		// path returns the socket path the daemon is given, for a server
		// that bound sock, after whatever happened to it since.
		path func(t *testing.T, sock string) string
		want error
	}{
		"its own server": {path: func(_ *testing.T, sock string) string { return sock }},
		"its own server, through a symlink": {path: func(t *testing.T, sock string) string {
			link := filepath.Join(shortDir(t), "link.sock")
			require.NoError(t, os.Symlink(sock, link))
			return link
		}},
		"its own server, through a hard link": {path: func(t *testing.T, sock string) string {
			alias := filepath.Join(filepath.Dir(sock), "alias.sock")
			require.NoError(t, os.Link(sock, alias))
			return alias
		}},
		"its own server, mode 0": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Chmod(sock, 0))
			return sock
		}},
		"replaced": {path: func(t *testing.T, sock string) string {
			moveSocketAside(t, sock)
			bind(t, sock)
			return sock
		}, want: daemon.ErrHerdrGone},
		"removed": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Remove(sock))
			return sock
		}, want: daemon.ErrHerdrGone},
		"a dangling symlink": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Remove(sock))
			link := filepath.Join(shortDir(t), "link.sock")
			require.NoError(t, os.Symlink(sock, link))
			return link
		}, want: daemon.ErrHerdrGone},
		"a regular file": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Remove(sock))
			require.NoError(t, os.WriteFile(sock, nil, 0o600))
			return sock
		}, want: daemon.ErrHerdrGone},
		"a FIFO": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Remove(sock))
			require.NoError(t, syscall.Mkfifo(sock, 0o600))
			return sock
		}, want: daemon.ErrHerdrGone},
		"a directory": {path: func(t *testing.T, sock string) string {
			require.NoError(t, os.Remove(sock))
			require.NoError(t, os.Mkdir(sock, 0o700))
			return sock
		}, want: daemon.ErrHerdrGone},
		"a parent it cannot search": {path: func(t *testing.T, sock string) string {
			if os.Geteuid() == 0 {
				t.Skip("root searches any directory")
			}
			dir := filepath.Dir(sock)
			require.NoError(t, os.Chmod(dir, 0)) //nolint:gosec // the class under test
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			return sock
		}, want: daemon.ErrHerdrGone},
		"no socket path": {path: func(*testing.T, string) string { return "" }, want: daemon.ErrHerdrGone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sock := filepath.Join(herdrDir(t), "h.sock")
			bind(t, sock)
			ident := mustIdentity(t, sock)

			guard := daemon.DialGuard(tc.path(t, sock), ident)
			require.NotNil(t, guard, "the collector's client checks every connection")
			err := guard()
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

// TestDialGuardReusedInode: if a replacement gets both the old inode number
// and the same birth time, the daemon cannot tell the servers apart and
// sends the request. A difference in birth time alone stops it.
func TestDialGuardReusedInode(t *testing.T) {
	t.Parallel()
	h := newHerdr(t, 22)
	saved := mustIdentity(t, h.path)
	h.restart()
	current := mustIdentity(t, h.path)

	// Model reuse in the saved record. The guard reads the replacement
	// from disk on each dial, whatever inode and clock resolution we got.
	o := daemon.Options{HerdrSocket: h.path}
	saved.Ino = current.Ino
	saved.Born = current.Born - 1
	_, err := daemon.ServerClient(o, saved).ListPanes(t.Context())
	require.ErrorIs(t, err, daemon.ErrHerdrGone)

	saved.Born = current.Born
	_, err = daemon.ServerClient(o, saved).ListPanes(t.Context())
	require.NoError(t, err, "equal identities pass the dial guard")
	requests := h.srv.Requests()
	require.Len(t, requests, 1)
	assert.Equal(t, "pane.list", requests[0].Method)
}

// TestRunStoreFailures: a state database the daemon cannot use stops it at
// startup with an error naming why, before it serves its socket. It leaves
// the lock free, so a daemon started once the cause is gone runs.
func TestRunStoreFailures(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		plant func(t *testing.T, db string)
		fix   func(t *testing.T, db string)
		want  error
	}{
		"state.db cannot be opened": {
			plant: func(t *testing.T, db string) { require.NoError(t, os.Mkdir(db, 0o700)) },
			fix:   func(t *testing.T, db string) { require.NoError(t, os.Remove(db)) },
			want:  store.ErrOpen,
		},
		"state.db is from a newer build": {
			plant: func(t *testing.T, db string) {
				raw, err := sql.Open("sqlite", db)
				require.NoError(t, err)
				defer raw.Close() //nolint:errcheck // test setup
				_, err = raw.ExecContext(t.Context(), fmt.Sprintf("PRAGMA user_version = %d", store.SchemaVersion()+1))
				require.NoError(t, err)
			},
			fix:  func(t *testing.T, db string) { require.NoError(t, os.Remove(db)) },
			want: store.ErrSchemaTooNew,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHerdr(t, 22)
			dir := shortDir(t)
			p := paths(t, dir, h)
			require.NoError(t, os.MkdirAll(p.Dir, 0o700))
			tc.plant(t, p.DB)

			r := run(t, opts(t, dir, h))
			require.ErrorIs(t, r.wait(t, ready), tc.want)
			assert.NoFileExists(t, p.Socket, "a daemon without its store never serves")

			tc.fix(t, p.DB)
			r = run(t, restarted(opts(t, dir, h)))
			assert.Equal(t, store.SchemaVersion(), r.healthy(t, dir, h).StoreVersion)
		})
	}
}

// clock is a test clock the daemon reads instead of the wall clock.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// TestRunPrunesFinishedHandoffs is A1's retention, run by the daemon: once at
// start, then once every PruneInterval of its clock, and not in between.
func TestRunPrunesFinishedHandoffs(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	h := newHerdr(t, 22)
	dir := shortDir(t)
	p := paths(t, dir, h)
	require.NoError(t, os.MkdirAll(p.Dir, 0o700))
	st, err := store.Open(t.Context(), p.DB)
	require.NoError(t, err)
	require.NoError(t, st.Close())
	raw, err := sql.Open("sqlite", p.DB)
	require.NoError(t, err)
	_, err = raw.ExecContext(t.Context(),
		"INSERT INTO workers (logical_id, project, grp, pane_id, generation, status, created_at) VALUES ('w', 'p', 'g', 'w1:p1', 1, 'active', 0)")
	require.NoError(t, err)
	for label, h := range map[string]struct {
		state   string
		updated time.Time
	}{
		"old":     {state: "acknowledged", updated: t0.Add(-15 * day)},
		"soon":    {state: "failed", updated: t0.Add(-14*day + time.Hour)},
		"pending": {state: "pending", updated: t0.Add(-30 * day)},
	} {
		_, err = raw.ExecContext(t.Context(),
			"INSERT INTO handoffs (logical_id, old_pane, new_pane, state, created_at, updated_at) VALUES ('w', ?, 'w1:p2', ?, ?, ?)",
			label, h.state, h.updated.UnixNano(), h.updated.UnixNano())
		require.NoError(t, err)
	}
	require.NoError(t, raw.Close())

	clk := &clock{now: t0}
	o := opts(t, dir, h)
	o.Now = clk.Now
	serving(t, o, h)
	handoffs := func() []string { return query(t, p.DB, "SELECT old_pane FROM handoffs ORDER BY old_pane") }
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual([]string{"pending", "soon"}, handoffs()) },
		ready, 10*time.Millisecond, "the prune at start removes the handoff past retention")

	clk.advance(2 * time.Hour) // "soon" is now past retention, but no prune is due
	time.Sleep(15 * o.Poll)
	assert.Equal(t, []string{"pending", "soon"}, handoffs(), "no prune runs before PruneInterval has passed")

	clk.advance(daemon.PruneInterval - 2*time.Hour - time.Nanosecond)
	time.Sleep(15 * o.Poll)
	assert.Equal(t, []string{"pending", "soon"}, handoffs(), "one nanosecond before PruneInterval, still no prune")

	clk.advance(time.Nanosecond) // exactly PruneInterval after the first prune
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual([]string{"pending"}, handoffs()) },
		ready, 10*time.Millisecond, "the next prune removes it; a pending handoff stays")
	assert.Equal(t, 24*time.Hour, daemon.PruneInterval)
}

// TestRunClosesTheStoreOnEveryExit: however the daemon exits, it closes the
// state database after the focus collector and the socket have stopped.
// SQLite removes state.db-wal and -shm when the last connection closes
// cleanly, so their absence is the proof.
func TestRunClosesTheStoreOnEveryExit(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		end  func(r *running, h *fakeHerdr)
		want error
	}{
		"cancelled":                  {end: func(r *running, _ *fakeHerdr) { r.cancel() }},
		"herdr's socket removed":     {end: func(_ *running, h *fakeHerdr) { h.stop() }, want: daemon.ErrHerdrGone},
		"herdr replaced":             {end: func(_ *running, h *fakeHerdr) { h.restart() }, want: daemon.ErrHerdrGone},
		"herdr crashed, socket left": {end: func(_ *running, h *fakeHerdr) { h.crash() }, want: daemon.ErrHerdrGone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHerdr(t, 22)
			h.focus("w1:p0")
			dir := shortDir(t)
			r := serving(t, opts(t, dir, h), h)
			h.nextStream(t)
			focusIs(t, dir, h, "w1:p0")
			db := paths(t, dir, h).DB
			require.FileExists(t, db+"-wal", "the running daemon holds the database open")

			tc.end(r, h)
			err := r.wait(t, ready)
			if tc.want == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.want)
			}
			assert.NoFileExists(t, db+"-wal", "the store was closed")
			assert.NoFileExists(t, db+"-shm", "the store was closed")
			assert.Equal(t, []string{"w1:p0"}, query(t, db, "SELECT pane_id FROM focus"), "what it recorded is durable")
		})
	}
}

// TestRunReturnsTheStoreCloseError: a close of the state database that fails
// is returned, not only logged, with ErrHerdrGone when the server went, so
// `daemon run`'s exit status shows it.
func TestRunReturnsTheStoreCloseError(t *testing.T) {
	t.Parallel()
	broken := errors.New("close failed")

	for name, tc := range map[string]struct {
		end  func(r *running, h *fakeHerdr)
		want error
	}{
		"cancelled":              {end: func(r *running, _ *fakeHerdr) { r.cancel() }},
		"herdr's socket removed": {end: func(_ *running, h *fakeHerdr) { h.stop() }, want: daemon.ErrHerdrGone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHerdr(t, 22)
			h.focus("w1:p0")
			dir := shortDir(t)
			r := serving(t, daemon.WithStoreClose(opts(t, dir, h), func(st *store.Store) error {
				return errors.Join(st.Close(), broken)
			}), h)
			h.nextStream(t)
			focusIs(t, dir, h, "w1:p0") // the store is open

			tc.end(r, h)
			err := r.wait(t, ready)
			require.ErrorIs(t, err, broken)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
		})
	}
}

// TestRunRetriesARefusedSubscription: herdr refusing events.subscribe is
// retried with backoff, not given up on, and focus is followed once it
// succeeds.
func TestRunRetriesARefusedSubscription(t *testing.T) {
	t.Parallel()
	h := newHerdr(t, 22)
	h.mu.Lock()
	h.refuse = 2
	h.mu.Unlock()
	h.focus("w1:p0")
	dir := shortDir(t)
	r := serving(t, opts(t, dir, h), h)

	s := h.nextStream(t)
	focusIs(t, dir, h, "w1:p0")
	s.lines <- herdrtest.PaneFocused("w1:p1", "w1")
	focusIs(t, dir, h, "w1:p1", "w1:p0")
	assert.Equal(t, 3, h.subscribes(), "two refused, the third followed")
	assert.True(t, r.alive())
}

// TestHealthReportsTheStore: health adds the store's schema version and its
// focus rows, read when asked, to what the daemon knows of itself. Rows that
// cannot be read are -1, never a plausible count.
func TestHealthReportsTheStore(t *testing.T) {
	t.Parallel()
	base := daemon.HealthInfo{PID: 4242, Version: "v", HerdrProtocol: 22}

	tests := map[string]struct {
		prepare func(t *testing.T, st *store.Store) context.Context
		rows    int
	}{
		"an empty history": {prepare: func(t *testing.T, _ *store.Store) context.Context { return t.Context() }, rows: 0},
		"three focus rows": {prepare: func(t *testing.T, st *store.Store) context.Context {
			for _, p := range []string{"a", "b", "c"} {
				require.NoError(t, st.RecordFocus(t.Context(), p, time.Now()))
			}
			return t.Context()
		}, rows: 3},
		"a store that cannot be read": {prepare: func(t *testing.T, st *store.Store) context.Context {
			require.NoError(t, st.Close())
			return t.Context()
		}, rows: -1},
		"a daemon that is stopping": {prepare: func(t *testing.T, _ *store.Store) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx
		}, rows: -1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "state.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			ctx := tc.prepare(t, st)

			got := daemon.HealthOver(ctx, st, base)
			assert.Equal(t, tc.rows, got.FocusRows)
			assert.Equal(t, store.SchemaVersion(), got.StoreVersion)
			got.FocusRows, got.StoreVersion = 0, 0
			assert.Equal(t, base, got, "everything else is the daemon's own")
		})
	}
}

// TestHealthAnswersWhileTheStoreIsBusy: a health client hears from a daemon
// whose state.db is held past the exchange, with rows -1, rather than taking
// it for one that is gone. Another connection holds the write lock, and the
// writes queued behind it hold the store's one connection in turn.
func TestHealthAnswersWhileTheStoreIsBusy(t *testing.T) {
	t.Parallel()
	dir := shortDir(t)
	db := filepath.Join(dir, "state.db")
	st, err := store.Open(t.Context(), db)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	other, err := sql.Open("sqlite", db)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	lock, err := other.Conn(t.Context())
	require.NoError(t, err)
	_, err = lock.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	var queued sync.WaitGroup
	for range 3 {
		queued.Go(func() { _ = st.RecordFocus(context.Background(), "w1:p1", time.Now()) })
	}
	t.Cleanup(func() {
		_, _ = lock.ExecContext(context.Background(), "ROLLBACK")
		_ = lock.Close()
		queued.Wait()
	})
	time.Sleep(200 * time.Millisecond) // the first write has the connection

	sock := filepath.Join(dir, "d.sock")
	stop, err := daemon.ServeHealth(t.Context(), sock, st, daemon.HealthInfo{PID: 7})
	require.NoError(t, err)
	t.Cleanup(stop)
	// Require room for delivery even when both five-second timers would
	// otherwise expire together and the reply could win the race.
	ctx, cancel := context.WithTimeout(t.Context(), 4600*time.Millisecond)
	defer cancel()
	got, err := daemon.Health(ctx, sock)
	require.NoError(t, err)
	assert.Equal(t, 7, got.PID)
	assert.Equal(t, -1, got.FocusRows, "the rows it could not read in time")
}

// TestBackoffIsBounded: the wait before each resubscribe doubles from 100 ms
// and never exceeds 30 s, however many attempts have failed.
func TestBackoffIsBounded(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		attempt int
		want    time.Duration
	}{
		"first":            {attempt: 0, want: 100 * time.Millisecond},
		"second":           {attempt: 1, want: 200 * time.Millisecond},
		"sixth":            {attempt: 5, want: 3200 * time.Millisecond},
		"last below cap":   {attempt: 8, want: 25600 * time.Millisecond},
		"at the cap":       {attempt: 9, want: 30 * time.Second},
		"far past the cap": {attempt: 1 << 30, want: 30 * time.Second},
		"negative":         {attempt: -1, want: 100 * time.Millisecond},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, daemon.Backoff(tc.attempt))
		})
	}
}

// TestServerClientKeepsOnlyTheTimeout: the daemon dials its own socket
// through its guarded client whatever client it was given, keeping only
// that client's Timeout, so a caller's bound still applies.
func TestServerClientKeepsOnlyTheTimeout(t *testing.T) {
	t.Parallel()
	given := herdr.Client{SocketPath: "/elsewhere/h.sock", Timeout: 7 * time.Second}
	c := daemon.ServerClient(daemon.Options{HerdrSocket: "/run/h.sock", Herdr: given}, daemon.Identity{})
	assert.Equal(t, "/run/h.sock", c.SocketPath)
	assert.Equal(t, 7*time.Second, c.Timeout)
	assert.NotNil(t, c.Dialed)

	c = daemon.ServerClient(daemon.Options{HerdrSocket: "/run/h.sock"}, daemon.Identity{})
	assert.Equal(t, "/run/h.sock", c.SocketPath)
	assert.Zero(t, c.Timeout, "no client given: herdr's own CallTimeout")
	assert.NotNil(t, c.Dialed)
}
