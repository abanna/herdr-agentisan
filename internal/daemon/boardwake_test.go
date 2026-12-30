package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// wakeRig is a boss's board served alone, and the hooks that wait on it.
type wakeRig struct {
	t       *testing.T
	st      *store.Store
	dir     string
	socket  string
	stop    func()
	waiting func() int
}

func newWakeRig(t *testing.T) *wakeRig {
	t.Helper()
	r := &wakeRig{t: t, st: boardStore(t), dir: shortDir(t)}
	r.serve()
	return r
}

// serve starts a daemon's life on the rig's board.
func (r *wakeRig) serve() {
	r.t.Helper()
	r.socket, r.stop, r.waiting = daemon.ServeBoard(r.t, r.dir, r.st, as(theBoss))
}

// inForce waits until n waits are in force.
func (r *wakeRig) inForce(n int) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.waiting() == n }, 10*time.Second, 5*time.Millisecond, "%d waits in force", n)
}

// own starts the boss's own wait.
func (r *wakeRig) own(ctx context.Context, req daemon.BoardWaitRequest) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := daemon.Workforce(ctx, r.socket, daemon.OpBoardWait, req)
		done <- err
	}()
	return done
}

// read is the boss reading its board.
func (r *wakeRig) read() {
	r.t.Helper()
	at, err := r.st.BoardStatus(r.t.Context(), "ha", store.ReaderBoss)
	require.NoError(r.t, err)
	_, err = r.st.MarkSeen(r.t.Context(), "ha", store.ReaderBoss, at.Newest)
	require.NoError(r.t, err)
}

func payload(session, event string) *strings.Reader {
	return strings.NewReader(fmt.Sprintf(`{"session_id":%q,"hook_event_name":%q}`, session, event))
}

// hook starts the hook Claude Code runs for session at event.
func (r *wakeRig) hook(ctx context.Context, session, event string) <-chan error {
	return r.processHook(ctx, "", session, event)
}

func (r *wakeRig) processHook(ctx context.Context, claude, session, event string) <-chan error {
	done := make(chan error, 1)
	socket := filepath.Join(r.dir, "d.sock")
	go func() { done <- daemon.BoardWake(ctx, socket, claude, payload(session, event), 10*time.Millisecond) }()
	return done
}

func ended(t *testing.T, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal(what)
		return nil
	}
}

// silent fails when a hook ended within a moment in which one that is woken
// has long ended.
func silent(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s: the hook ended: %v", what, err)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestAHookOutlivesTheBossesOwnWait (A90, #361): however the boss's own wait
// ends, and whichever began first, the one hook of an idle boss is still
// there for the next post, and tells none the own wait answered with.
func TestAHookOutlivesTheBossesOwnWait(t *testing.T) {
	t.Parallel()
	filter := &[]string{}
	for _, ownFirst := range []bool{true, false} {
		for what, req := range map[string]daemon.BoardWaitRequest{
			"timeout": {Timeout: 3 * time.Second}, "timeout, filtered": {Timeout: 3 * time.Second, Skip: filter},
			"post": {}, "post, filtered": {Skip: filter},
			"kill": {}, "kill, filtered": {Skip: filter},
			"restart": {},
		} {
			t.Run(fmt.Sprintf("own first %t, %s", ownFirst, what), func(t *testing.T) {
				t.Parallel()
				r := newWakeRig(t)
				ctx, kill := context.WithCancel(t.Context())
				defer kill()
				var own, hook <-chan error
				// The hook that is there first began with the session, which
				// is told of every unread post, but of none twice.
				if ownFirst {
					own = r.own(ctx, req)
					r.inForce(1)
					hook = r.hook(t.Context(), "s1", "Stop")
				} else {
					hook = r.hook(t.Context(), "s1", "SessionStart")
					r.inForce(1)
					own = r.own(ctx, req)
				}
				r.inForce(2)
				switch kind, _, _ := strings.Cut(what, ","); kind {
				case "timeout":
					require.NoError(t, ended(t, own, "the own wait did not time out"))
				case "post":
					boardPost(t, r.st, "ha", "for the boss's own wait")
					require.NoError(t, ended(t, own, "the own wait was not woken"))
					silent(t, hook, "told twice")
				case "kill":
					kill()
					require.Error(t, ended(t, own, "the killed wait's client did not end"))
				case "restart":
					r.stop()
					require.Error(t, ended(t, own, "the own wait outlived its daemon"))
					r.serve()
				}
				r.inForce(1)
				boardPost(t, r.st, "ha", "with nobody but the hook")
				require.ErrorIs(t, ended(t, hook, "the hook was gone"), daemon.ErrPostsWait)
			})
		}
	}
}

// TestASecondClaudeTakesNoPlace (A90, #361): another session in the boss's
// place waits beside the first; it leaving takes nothing from it, and two that
// stay are both told.
func TestASecondClaudeTakesNoPlace(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	first := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	ctx, leave := context.WithCancel(t.Context())
	second := r.hook(ctx, "s2", "SessionStart")
	r.inForce(2)
	leave()
	require.NoError(t, ended(t, second, "a hook that is ended says nothing"))
	r.inForce(1)
	third := r.hook(t.Context(), "s3", "Stop")
	r.inForce(2)
	boardPost(t, r.st, "ha", "wake")
	require.ErrorIs(t, ended(t, first, "the first session was displaced"), daemon.ErrPostsWait)
	require.ErrorIs(t, ended(t, third, "the other session was not told"), daemon.ErrPostsWait)
}

// TestHooksDoNotStack (A90, #361): each turn's end starts a hook, and a
// session keeps the newest only, with a daemon there or not.
func TestHooksDoNotStack(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	older := r.hook(t.Context(), "s1", "SessionStart")
	r.inForce(1)
	newer := r.hook(t.Context(), "s1", "Stop")
	require.NoError(t, ended(t, older, "two hooks of a session stacked"))
	r.inForce(1)

	r.stop()
	for range 3 {
		older = newer
		newer = r.hook(t.Context(), "s1", "Stop")
		require.NoError(t, ended(t, older, "two hooks of a session stacked without a daemon"))
	}
	other := r.hook(t.Context(), "s2", "Stop")
	silent(t, newer, "another session's hook ended it")
	r.serve()
	r.inForce(2)
	boardPost(t, r.st, "ha", "wake")
	require.ErrorIs(t, ended(t, newer, "the newest hook was not woken"), daemon.ErrPostsWait)
	require.ErrorIs(t, ended(t, other, "the other session was not woken"), daemon.ErrPostsWait)
}

// notePath is the file the hooks of session s1 share in dir.
func notePath(dir string) string {
	return filepath.Join(dir, "wake", fmt.Sprintf("%x", sha256.Sum256([]byte("s1"))))
}

// claim leaves in dir what a hook of session s1 that begins in an hour would.
func claim(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(notePath(dir)), 0o700))
	require.NoError(t, os.WriteFile(notePath(dir), fmt.Append(nil, time.Now().Add(time.Hour).UnixNano(), " 0 0"), 0o600))
}

// TestALateHookTakesNoPlace (A90, #361): a session's older hook whose
// placement took so long that it reached the board after the newer one ends,
// and the newer one is there for the next post. With no note to tell them
// apart, the last to reach the board stays, and one is there all the same.
func TestALateHookTakesNoPlace(t *testing.T) {
	t.Parallel()
	for _, noted := range []bool{true, false} {
		t.Run(fmt.Sprintf("noted %t", noted), func(t *testing.T) {
			t.Parallel()
			st, dir := boardStore(t), shortDir(t)
			if !noted {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "wake"), nil, 0o600))
			}
			entered, resume := make(chan struct{}), make(chan struct{})
			var placed atomic.Int64
			_, _, waiting := daemon.ServeBoard(t, dir, st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
				if placed.Add(1) == 1 {
					close(entered)
					<-resume
				}
				return theBoss, nil
			})
			r := &wakeRig{t: t, st: st, dir: dir, waiting: waiting}
			older := r.hook(t.Context(), "s1", "SessionStart")
			<-entered
			newer := r.hook(t.Context(), "s1", "Stop")
			r.inForce(1)
			close(resume)
			leaves, stays := older, newer
			if !noted {
				leaves, stays = newer, older
			}
			require.NoError(t, ended(t, leaves, "two hooks of a session stacked"))
			r.inForce(1)
			boardPost(t, st, "ha", "with one hook left")
			require.ErrorIs(t, ended(t, stays, "no hook was left"), daemon.ErrPostsWait)
		})
	}
}

// TestAHookOutlivesItsSuccessor (A90, #361): a newer hook of the session that
// left its stamp and died before it waited takes no wake with it: the older
// one, answered or timed out, still tells.
func TestAHookOutlivesItsSuccessor(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	claim(t, r.dir)
	boardPost(t, r.st, "ha", "with the newer hook dead")
	require.ErrorIs(t, ended(t, hook, "the older hook was gone"), daemon.ErrPostsWait)

	dir := shortDir(t)
	var asked atomic.Int64
	daemon.ServeWaits(t, filepath.Join(dir, "d.sock"), func(daemon.BoardWaitRequest) (daemon.BoardStateResult, string) {
		if asked.Add(1) == 1 {
			claim(t, dir)
			return daemon.BoardStateResult{TimedOut: true}, ""
		}
		return daemon.BoardStateResult{Newest: 1, Unread: 1}, ""
	})
	require.ErrorIs(t, ended(t, (&wakeRig{t: t, dir: dir}).hook(t.Context(), "s1", "Stop"), "the timed out hook"), daemon.ErrPostsWait)
}

// TestOneRefusalEndsNoListener (A90, #361) is the checker's probe: a newer
// hook left its stamp and died, and the older one, refused once, asks again a
// pause later. Refused again, it leaves, as the newer one may well wait, and
// at once where the newer one took its place.
func TestOneRefusalEndsNoListener(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code           string
		refusals, asks int64
		want           error
	}{{"not_ready", 1, 2, daemon.ErrPostsWait}, {"not_ready", 5, 2, nil}, {"superseded", 5, 1, nil}} {
		dir := shortDir(t)
		var asked atomic.Int64
		daemon.ServeWaits(t, filepath.Join(dir, "d.sock"), func(daemon.BoardWaitRequest) (daemon.BoardStateResult, string) {
			if asked.Add(1) == 1 {
				claim(t, dir)
			}
			if asked.Load() <= tc.refusals {
				return daemon.BoardStateResult{}, tc.code
			}
			return daemon.BoardStateResult{Newest: 1, Unread: 1}, ""
		})
		err := ended(t, (&wakeRig{t: t, dir: dir}).hook(t.Context(), "s1", "Stop"), "the older hook asks on")
		require.ErrorIs(t, err, tc.want, "%d times %s", tc.refusals, tc.code)
		assert.Equal(t, tc.asks, asked.Load(), "%d times %s", tc.refusals, tc.code)
	}
}

// TestAClockSetBackEndsNoHook (A90, #361): a stamp the session's last hook
// left ahead of the clock does not end the next one, even where it cannot be
// replaced.
func TestAClockSetBackEndsNoHook(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	claim(t, r.dir)
	require.NoError(t, os.Chmod(notePath(r.dir), 0o400))
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	r.stop()
	silent(t, hook, "with its daemon gone")
	r.serve()
	boardPost(t, r.st, "ha", "after the clock was set back")
	require.ErrorIs(t, ended(t, hook, "the hook was gone"), daemon.ErrPostsWait)
}

// TestAHookWithoutItsNoteStillWakes (A90, #361): where the note cannot be
// written, a session still has its one hook, which tells the boss at every
// turn's end until it reads, and the line says so and why.
func TestAHookWithoutItsNoteStillWakes(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "wake"), nil, 0o600))
	older := r.hook(t.Context(), "s1", "SessionStart")
	r.inForce(1)
	newer := r.hook(t.Context(), "s1", "Stop")
	require.NoError(t, ended(t, older, "two hooks of a session stacked"))
	boardPost(t, r.st, "ha", "first")
	for range 4 {
		err := ended(t, newer, "a hook without its note")
		require.ErrorIs(t, err, daemon.ErrPostsWait)
		require.ErrorContains(t, err, "[agentisan] 1 unread on your team's board. Run: herdr-agentisan board read (said after every turn until you do: open "+notePath(r.dir))
		newer = r.hook(t.Context(), "s1", "Stop")
	}
	require.ErrorIs(t, ended(t, newer, "a hook without its note"), daemon.ErrPostsWait)
	r.read()
	silent(t, r.hook(t.Context(), "s1", "Stop"), "told of a post that was read")
}

// TestHooksWithoutNotesAreOneAgain (A90, #361): while the daemon is away and
// no note can be written nothing tells a session's hooks apart, so they add
// up; once it is back one of them stays, and wakes the boss.
func TestHooksWithoutNotesAreOneAgain(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "wake"), nil, 0o600))
	r.stop()
	done := make(chan error, 4)
	for range 4 {
		hook := r.hook(t.Context(), "s1", "Stop")
		go func() { done <- <-hook }()
	}
	silent(t, done, "with no daemon")
	r.serve()
	for range 3 {
		require.NoError(t, ended(t, done, "the hooks still add up"))
	}
	r.inForce(1)
	boardPost(t, r.st, "ha", "with the daemon back")
	require.ErrorIs(t, ended(t, done, "no hook was left"), daemon.ErrPostsWait)
}

// TestASessionIsRemindedOnce (A90, #361): what a hook says while a question
// form is open joins the turn that runs, and Claude can end it without
// reading, so the next turn's end says it once more. After that a boss that
// does not read is left alone, or it would never rest, a daemon restart
// included. A newer post, another session and a session that starts are told.
func TestASessionIsRemindedOnce(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	told := func(session, event, what string) {
		t.Helper()
		require.ErrorIs(t, ended(t, r.hook(t.Context(), session, event), what), daemon.ErrPostsWait)
	}
	boardPost(t, r.st, "ha", "first")
	told("s1", "Stop", "a post made before the hook ran")
	told("s1", "Stop", "a turn that ended without reading")
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	silent(t, hook, "the same post a third time")
	r.stop()
	r.serve()
	r.inForce(1)
	silent(t, hook, "the same post after a daemon restart")
	hook = r.hook(t.Context(), "s1", "Stop")
	silent(t, hook, "the same post at a turn's end after a daemon restart")
	boardPost(t, r.st, "ha", "second")
	require.ErrorIs(t, ended(t, hook, "a newer post was not told"), daemon.ErrPostsWait)
	told("s2", "Stop", "another session was told nothing")
	told("s1", "SessionStart", "a session that starts again was told nothing")
}

// TestAHookDoesNotRepeatTheOwnWait (A90): the boss's own wait ended for a
// post while it was busy; its hook at that turn's end does not wake it a
// second time, and a new session's still tells it.
func TestAHookDoesNotRepeatTheOwnWait(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	boardPost(t, r.st, "ha", "first")
	require.NoError(t, ended(t, r.own(t.Context(), daemon.BoardWaitRequest{}), "the own wait"))
	silent(t, r.hook(t.Context(), "s1", "Stop"), "told twice")
	require.ErrorIs(t, ended(t, r.hook(t.Context(), "s2", "SessionStart"), "a new session was told nothing"), daemon.ErrPostsWait)
	require.NoError(t, ended(t, r.own(t.Context(), daemon.BoardWaitRequest{}), "the own wait answers for every unread post, as before"))
}

// TestAHookIsPlacedAgainBeforeItTells (A90, #361): a pane that stopped being
// the boss's while its hook waited is told nothing, one the daemon cannot
// place yet only once it can.
func TestAHookIsPlacedAgainBeforeItTells(t *testing.T) {
	t.Parallel()
	st, dir := boardStore(t), shortDir(t)
	var refusal atomic.Pointer[error]
	place := func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		if err := refusal.Load(); err != nil {
			return daemon.BoardCaller{}, *err
		}
		return theBoss, nil
	}
	_, _, waiting := daemon.ServeBoard(t, dir, st, place)
	r := &wakeRig{t: t, st: st, dir: dir, waiting: waiting}
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	refusal.Store(new(error(daemon.ErrNotReady)))
	boardPost(t, st, "ha", "while the pane may be a worker's")
	silent(t, hook, "told a pane the daemon cannot place")
	refusal.Store(nil)
	require.ErrorIs(t, ended(t, hook, "the hook was gone once its pane was placed"), daemon.ErrPostsWait)
	r.read()

	hook = r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	refusal.Store(new(error(daemon.ErrNotAllowed)))
	boardPost(t, st, "ha", "once the pane is a worker's")
	require.NoError(t, ended(t, hook, "the hook waits on in a worker's pane"))
}

// TestAHookIsForABoardBossOnly (A90, #361): a boss whose mail is typed, by
// its team's setting or because it runs Codex, is told nothing, unread posts
// or not; one whose agent the daemon has not seen yet once it is.
func TestAHookIsForABoardBossOnly(t *testing.T) {
	t.Parallel()
	st, dir := boardStore(t), shortDir(t)
	var mode atomic.Int64
	mode.Store(int64(notice.DeliverTyped))
	_, _, waiting := daemon.ServeWakes(t, dir, st, as(theBoss), func(string) notice.Delivery { return notice.Delivery(mode.Load()) })
	r := &wakeRig{t: t, st: st, dir: dir, waiting: waiting}
	require.NoError(t, ended(t, r.hook(t.Context(), "s1", "Stop"), "a typed boss's hook waits"))
	boardPost(t, st, "ha", "left from when the board was on")
	require.NoError(t, ended(t, r.processHook(t.Context(), "claude 7 9", "s1", "Stop"), "a typed boss's hook waits"))

	mode.Store(int64(notice.DeliverHeld))
	hook := r.hook(t.Context(), "s1", "Stop")
	silent(t, hook, "the boss's agent is not known yet")
	mode.Store(int64(notice.DeliverBoard))
	require.ErrorIs(t, ended(t, hook, "the hook was gone once the agent was known"), daemon.ErrPostsWait)
	r.read()

	hook = r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	mode.Store(int64(notice.DeliverTyped))
	boardPost(t, st, "ha", "after the boss changed to Codex")
	require.NoError(t, ended(t, hook, "a boss whose mail became typed was not let go"))
}

// TestAPlacementReadsTheDeliveryOnce (A90, #361): a hook is placed by one
// reading of how its boss gets its mail, so one that turned to typed before
// the hook tells lets it go.
func TestAPlacementReadsTheDeliveryOnce(t *testing.T) {
	t.Parallel()
	st, dir := boardStore(t), shortDir(t)
	var readings atomic.Int64
	_, _, waiting := daemon.ServeWakes(t, dir, st, as(theBoss), func(string) notice.Delivery {
		if readings.Add(1)%2 == 1 {
			return notice.DeliverBoard
		}
		return notice.DeliverTyped
	})
	r := &wakeRig{t: t, st: st, dir: dir, waiting: waiting}
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	boardPost(t, st, "ha", "as the boss's mail becomes typed")
	require.NoError(t, ended(t, hook, "a boss whose mail became typed was not let go"))
}

// TestAWaitEndsWithItsCaller (A90): a boss's own wait that was killed does
// not hold its place, and one whose client closes its sending side counts as
// gone, since a closed connection looks the same.
func TestAWaitEndsWithItsCaller(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	ctx, kill := context.WithCancel(t.Context())
	own := r.own(ctx, daemon.BoardWaitRequest{})
	r.inForce(1)
	kill()
	require.Error(t, ended(t, own, "the killed wait's client did not end"))
	r.inForce(0)
	got := request(t, r.socket, []byte(`{"v":1,"op":"board.wait","args":{}}`+"\n"))
	assert.Equal(t, false, got["ok"], "a half-closed wait is a wait whose caller left")
}

// TestAHookIsTheBossesOnly (A90): the user's dashboard is never woken, and a
// hook takes no filter.
func TestAHookIsTheBossesOnly(t *testing.T) {
	t.Parallel()
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), boardStore(t), as(theUser))
	_, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Wake: "s1", Timeout: 50 * time.Millisecond})
	assert.Equal(t, "not_allowed", refusedWith(t, err))
	_, err = boardOp[daemon.BoardStateResult](t, newWakeRig(t).socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Wake: "s1", Skip: &[]string{}, Timeout: 50 * time.Millisecond})
	assert.Equal(t, "bad_request", refusedWith(t, err))
}

// TestTheHooksLine (A90): the one line Claude is shown counts the unread
// posts and names the command.
func TestTheHooksLine(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	boardPost(t, r.st, "ha", "first")
	assert.EqualError(t, ended(t, r.hook(t.Context(), "s1", "Stop"), "one post"), "[agentisan] 1 unread on your team's board. Run: herdr-agentisan board read")
	boardPost(t, r.st, "ha", "second")
	assert.EqualError(t, ended(t, r.hook(t.Context(), "s1", "Stop"), "two posts"), "[agentisan] 2 unread on your team's board. Run: herdr-agentisan board read")
}

// TestAHookAsksAgain (A90, #361): an idle boss starts no other hook, so its
// one asks again after a wait's timeout and after each refusal that can pass,
// a daemon's from before the hook and superseded included, as no newer hook
// of its session has left a stamp. Where it has no place it ends.
func TestAHookAsksAgain(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"timed_out", "timeout", "daemon_gone", "not_ready", "herdr_failed", "store_failed", "failed", "bad_request", "superseded"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			dir := shortDir(t)
			asked := make(chan daemon.BoardWaitRequest, 99)
			daemon.ServeWaits(t, filepath.Join(dir, "d.sock"), func(req daemon.BoardWaitRequest) (daemon.BoardStateResult, string) {
				asked <- req
				switch {
				case len(asked) > 1:
					return daemon.BoardStateResult{Newest: 1, Unread: 1}, ""
				case first == "timed_out":
					return daemon.BoardStateResult{TimedOut: true}, ""
				}
				return daemon.BoardStateResult{}, first
			})
			r := &wakeRig{t: t, dir: dir}
			require.ErrorIs(t, ended(t, r.hook(t.Context(), "s1", "SessionStart"), "the hook asked no more"), daemon.ErrPostsWait)
			assert.Nil(t, (<-asked).After, "a session that starts asks for every unread post")
			assert.Equal(t, first == "timed_out", (<-asked).After != nil, "and once it was answered only for what it was not told")
		})
	}
	for _, code := range []string{"not_allowed", "unknown_op"} {
		dir := shortDir(t)
		daemon.ServeWaits(t, filepath.Join(dir, "d.sock"), func(daemon.BoardWaitRequest) (daemon.BoardStateResult, string) {
			return daemon.BoardStateResult{}, code
		})
		require.NoError(t, ended(t, (&wakeRig{t: t, dir: dir}).hook(t.Context(), "s1", "Stop"), code))
	}
	for _, body := range []string{"", "not json", "{}"} {
		require.NoError(t, daemon.BoardWake(t.Context(), filepath.Join(shortDir(t), "d.sock"), "", strings.NewReader(body), time.Minute), body)
	}
}

// TestAWaitingHookAsksSeldom (A90, #361): a hook that is refused for an hour,
// for whichever reason, asks once a pause, and takes its place within one
// pause of the daemon being ready. The daemon runs outside the bubble, so the
// hour is simulated and passes only while the hook pauses.
func TestAWaitingHookAsksSeldom(t *testing.T) {
	t.Parallel()
	require.Equal(t, 10*time.Second, daemon.WakeRetry, "A90 promises it")
	for _, code := range []string{"not_ready", "herdr_failed", "store_failed", "failed", "timeout", "bad_request", "daemon_gone", "superseded"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			sock := filepath.Join(shortDir(t), "d.sock")
			var asked atomic.Int64
			var ready atomic.Bool
			daemon.ServeWaits(t, sock, func(daemon.BoardWaitRequest) (daemon.BoardStateResult, string) {
				asked.Add(1)
				if ready.Load() {
					return daemon.BoardStateResult{Newest: 1, Unread: 1}, ""
				}
				return daemon.BoardStateResult{}, code
			})
			synctest.Test(t, func(t *testing.T) {
				hook := make(chan error, 1)
				go func() { hook <- daemon.BoardWake(t.Context(), sock, "", payload("s1", "Stop"), daemon.WakeRetry) }()
				time.Sleep(time.Hour + daemon.WakeRetry/2)
				assert.LessOrEqual(t, asked.Load(), int64(time.Hour/daemon.WakeRetry)+1, "asks in an hour of %s", code)
				ready.Store(true)
				start := time.Now()
				require.ErrorIs(t, <-hook, daemon.ErrPostsWait)
				assert.LessOrEqual(t, time.Since(start), daemon.WakeRetry, "it took its place late")
			})
		})
	}
}

// TestAParkedHookAsksOnce (A90, #361): a hook the daemon placed waits on that
// one ask, past the time a plain exchange gets.
func TestAParkedHookAsksOnce(t *testing.T) {
	t.Parallel()
	st, dir := boardStore(t), shortDir(t)
	var placed atomic.Int64
	_, _, waiting := daemon.ServeBoard(t, dir, st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		placed.Add(1)
		return theBoss, nil
	})
	r := &wakeRig{t: t, st: st, dir: dir, waiting: waiting}
	hook := r.hook(t.Context(), "s1", "Stop")
	r.inForce(1)
	time.Sleep(daemon.IOTimeout + time.Second)
	assert.Equal(t, int64(1), placed.Load(), "a parked hook asked again")
	boardPost(t, st, "ha", "after a long wait")
	require.ErrorIs(t, ended(t, hook, "the parked hook was gone"), daemon.ErrPostsWait)
}

// TestSendWakesABoardBoss (A90, #361) runs a whole daemon: a worker's send
// wakes a Claude boss whose team is on the board, with nothing typed; a typed
// team's boss and a Codex boss are told nothing of posts left on theirs.
func TestSendWakesABoardBoss(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"board", "typed", "codex"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			th, _, dir := haTeam(t)
			asSender(th, "w14:p1")
			cfg := boardConfig(t)
			if mode == "typed" {
				cfg = workforceConfig(t)
			}
			if mode == "codex" {
				th.mu.Lock()
				for _, p := range th.panes {
					if p["pane_id"] == "w14:p1" {
						p["agent"] = "codex"
					}
				}
				th.mu.Unlock()
			}
			st := stateStore(t, dir, th)
			serving(t, teamOpts(t, dir, th, cfg), th.fakeHerdr)
			sock := socketPath(t, dir, th.path)
			hook := make(chan error, 1)
			go func() { hook <- daemon.BoardWake(t.Context(), sock, "", payload("s1", "Stop"), 10*time.Millisecond) }()
			if mode != "board" {
				boardPost(t, st, "ha", "left from when the board was on")
				require.NoError(t, ended(t, hook, "the hook waits on"))
				return
			}
			raw, err := daemon.Workforce(t.Context(), sock, daemon.OpSend, workforce.SendRequest{To: "boss", Body: "done", CallerPane: "w14:p2"})
			require.NoError(t, err)
			var sent workforce.SendResult
			require.NoError(t, json.Unmarshal(raw, &sent))
			require.ErrorIs(t, ended(t, hook, "the send woke nobody"), daemon.ErrPostsWait)
			eventuallyState(t, st, sent.ID, store.MessageDelivered)
			assert.Zero(t, prompts(th.srv), "nothing typed into the boss")
		})
	}
}

// TestAHookEndsWithItsContext (A90): one that Claude Code ends says nothing.
func TestAHookEndsWithItsContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	hook := (&wakeRig{t: t, dir: shortDir(t)}).hook(ctx, "s1", "Stop")
	cancel()
	err := ended(t, hook, "the hook ran on")
	require.False(t, errors.Is(err, daemon.ErrPostsWait), err)
	require.NoError(t, err)
}

// The daemon must replace the wait and the old client must stay gone.
// A post sent after the handoff wakes exactly the remaining client.
func TestOneWakeAfterConversationChange(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"clear", "compact", "resume"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			r := newWakeRig(t)
			older := r.processHook(t.Context(), "claude 7 9", "before", "Stop")
			r.inForce(1)
			newer := r.startConversation("after", source)
			require.NoError(t, ended(t, older, "previous conversation still waits"))
			r.inForce(1)
			boardPost(t, r.st, "ha", "for the new conversation")
			err := ended(t, newer, "lost the first post after takeover")
			require.ErrorIs(t, err, daemon.ErrPostsWait)
			assert.ErrorContains(t, err, "1 unread")
			r.inForce(0)
		})
	}
}

func TestWakeTakeoverDuringDaemonRestart(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	older := r.processHook(t.Context(), "claude 7 9", "before", "Stop")
	r.inForce(1)
	r.stop()
	newer := r.processHook(t.Context(), "claude 7 9", "after", "SessionStart")
	require.NoError(t, ended(t, older, "older hook kept retrying without a daemon"))
	boardPost(t, r.st, "ha", "posted while down")
	r.serve()
	require.ErrorIs(t, ended(t, newer, "the post was lost on restart"), daemon.ErrPostsWait)
	r.inForce(0)
}

func TestSeparateClaudesSharingAConversation(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]string{"other process": "claude 8 9", "reused PID": "claude 7 10"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newWakeRig(t)
			first := r.processHook(t.Context(), "claude 7 9", "same", "Stop")
			r.inForce(1)
			second := r.processHook(t.Context(), key, "same", "SessionStart")
			r.inForce(2)
			boardPost(t, r.st, "ha", "one post for both")
			require.ErrorIs(t, ended(t, first, "first displaced"), daemon.ErrPostsWait)
			require.ErrorIs(t, ended(t, second, "second displaced"), daemon.ErrPostsWait)
		})
	}
}

func TestWakeTakeoverLeavesTheManualWaitInPlace(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	own := r.own(t.Context(), daemon.BoardWaitRequest{})
	r.inForce(1)
	old := r.processHook(t.Context(), "claude 7 9", "before", "Stop")
	r.inForce(2)
	next := r.processHook(t.Context(), "claude 7 9", "after", "SessionStart")
	require.NoError(t, ended(t, old, "old wait survived"))
	r.inForce(2)
	boardPost(t, r.st, "ha", "for the manual wait")
	require.NoError(t, ended(t, own, "manual wait displaced"))
	silent(t, next, "manual wait's post repeated")
	r.read()
	boardPost(t, r.st, "ha", "for the hook")
	require.ErrorIs(t, ended(t, next, "hook lost the next post"), daemon.ErrPostsWait)
}

// Observe the refusal on the wire before BoardWake turns it into a silent exit.
func TestProcessWakeSupersedesBeforeAnyPost(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	older := r.own(t.Context(), daemon.BoardWaitRequest{Wake: "claude 7 9"})
	r.inForce(1)
	newer := r.processHook(t.Context(), "claude 7 9", "after", "SessionStart")
	require.Equal(t, "superseded", refusedWith(t, ended(t, older, "no refusal")))
	boardPost(t, r.st, "ha", "first post")
	require.ErrorIs(t, ended(t, newer, "new hook displaced"), daemon.ErrPostsWait)
}

func (r *wakeRig) startConversation(session, source string) <-chan error {
	start := fmt.Sprintf(`{"session_id":%q,"hook_event_name":"SessionStart","source":%q}`, session, source)
	done := make(chan error, 1)
	socket := r.socket
	go func() {
		done <- daemon.BoardWake(r.t.Context(), socket, "claude 7 9", strings.NewReader(start), 10*time.Millisecond)
	}()
	return done
}

// An unread post can outlive the conversation. A fresh start tells of it
// and allows one reminder, even when the session ID stays the same.
func TestSessionStartRenewsOneReminder(t *testing.T) {
	t.Parallel()
	for source, session := range map[string]string{"clear": "after", "compact": "before", "resume": "before"} {
		for _, before := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/told_%d", source, before), func(t *testing.T) {
				t.Parallel()
				r := newWakeRig(t)
				boardPost(t, r.st, "ha", "still unread")
				for _, event := range []string{"SessionStart", "Stop"}[:before] {
					hook := r.processHook(t.Context(), "claude 7 9", "before", event)
					require.ErrorIs(t, ended(t, hook, "not told before restart"), daemon.ErrPostsWait)
				}
				require.ErrorIs(t, ended(t, r.startConversation(session, source), "not told at start"), daemon.ErrPostsWait)
				r.checkReminder(session)
			})
		}
	}
}

// A turn can finish while the daemon is away. Its Stop replaces SessionStart
// before either can answer, so Stop must still tell of the unread post.
func TestSessionStartWhileDaemonAway(t *testing.T) {
	t.Parallel()
	for source, session := range map[string]string{"clear": "after", "compact": "before", "resume": "before"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			r := newWakeRig(t)
			boardPost(t, r.st, "ha", "still unread")
			for _, event := range []string{"SessionStart", "Stop"} {
				hook := r.processHook(t.Context(), "claude 7 9", "before", event)
				require.ErrorIs(t, ended(t, hook, "not told before restart"), daemon.ErrPostsWait)
			}
			old := r.processHook(t.Context(), "claude 7 9", "before", "Stop")
			r.inForce(1)
			r.stop()
			start := r.startConversation(session, source)
			require.NoError(t, ended(t, old, "start did not take over"))
			stop := r.processHook(t.Context(), "claude 7 9", session, "Stop")
			require.NoError(t, ended(t, start, "stop did not take over"))
			r.serve()
			require.ErrorIs(t, ended(t, stop, "unread post lost during restart"), daemon.ErrPostsWait)
			r.checkReminder(session)
		})
	}
}

func (r *wakeRig) checkReminder(session string) {
	r.t.Helper()
	stop := func() <-chan error { return r.processHook(r.t.Context(), "claude 7 9", session, "Stop") }
	require.ErrorIs(r.t, ended(r.t, stop(), "missing reminder"), daemon.ErrPostsWait)
	next := stop()
	r.inForce(1)
	silent(r.t, next, "unread post announced a third time")
	boardPost(r.t, r.st, "ha", "newer post")
	require.ErrorIs(r.t, ended(r.t, next, "newer post missed"), daemon.ErrPostsWait)
}

// The wake note survives restoring an older database (#425).
func TestBoardWakeAfterRestore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		waiting, catchUp bool
	}{
		{"post before hook", false, false},
		{"hook before post", true, false},
		{"catch up after hook saw rollback", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &wakeRig{t: t, dir: shortDir(t)}
			dir, err := os.OpenRoot(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { _ = dir.Close() })
			open := func() *store.Store {
				t.Helper()
				st, err := store.Open(t.Context(), filepath.Join(dir.Name(), "state.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = st.Close() })
				return st
			}
			r.st = open()
			boardPost(t, r.st, "ha", "read before backup")
			r.read()
			require.NoError(t, r.st.Close())
			backup, err := dir.ReadFile("state.db")
			require.NoError(t, err)

			r.st = open()
			r.serve()
			boardPost(t, r.st, "ha", "before restore")
			if !tc.catchUp {
				boardPost(t, r.st, "ha", "newest before restore")
			}
			stop := func() <-chan error { return r.processHook(t.Context(), "claude 7 9", "s1", "Stop") }
			for range 2 {
				require.ErrorIs(t, ended(t, stop(), "before restore"), daemon.ErrPostsWait)
			}
			r.stop()
			require.NoError(t, r.st.Close())
			require.NoError(t, dir.WriteFile("state.db", backup, 0o600))
			r.st = open()
			r.serve()
			var hook <-chan error
			if tc.waiting {
				hook = stop()
				r.inForce(1)
				silent(t, hook, "nothing unread after restore")
			}
			post := boardPost(t, r.st, "ha", "after restore")
			require.Equal(t, int64(2), post.Seq)
			if !tc.waiting {
				hook = stop()
			}
			err = ended(t, hook, "new post after restore woke nobody")
			require.ErrorIs(t, err, daemon.ErrPostsWait)
			require.ErrorContains(t, err, "1 unread")
			if tc.waiting && !tc.catchUp {
				// The next post arrives before the reminder. The old
				// number must no longer suppress this wake.
				boardPost(t, r.st, "ha", "another after restore")
				require.ErrorIs(t, ended(t, stop(), "old note survived the wake"), daemon.ErrPostsWait)
			}
			r.checkReminder("s1")
		})
	}
}

func TestBoardWakeAfterRestartWithoutRestore(t *testing.T) {
	t.Parallel()
	r := newWakeRig(t)
	boardPost(t, r.st, "ha", "still unread")
	stop := func() <-chan error { return r.processHook(t.Context(), "claude 7 9", "s1", "Stop") }
	for range 2 {
		require.ErrorIs(t, ended(t, stop(), "before restart"), daemon.ErrPostsWait)
	}
	r.stop()
	r.serve()
	hook := stop()
	r.inForce(1)
	silent(t, hook, "restart repeated an old wake")
	boardPost(t, r.st, "ha", "after restart")
	require.ErrorIs(t, ended(t, hook, "new post after restart"), daemon.ErrPostsWait)
}
