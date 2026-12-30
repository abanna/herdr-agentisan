package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

var boardNow = time.Date(2026, 10, 23, 6, 0, 0, 0, time.UTC)

func boardStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func boardPost(t *testing.T, st *store.Store, project, body string) store.BoardPost {
	t.Helper()
	p, err := st.Post(t.Context(), store.BoardPost{Project: project, Channel: store.ChannelTeam, Author: store.Address{Kind: store.KindWorker, ID: "ha-coder-1"}, Kind: "post", Body: body, At: boardNow})
	require.NoError(t, err)
	return p
}

// as places every caller as who.
func as(who daemon.BoardCaller) func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
	return func(context.Context, daemon.Peer) (daemon.BoardCaller, error) { return who, nil }
}

var (
	theBoss = daemon.BoardCaller{Project: "ha", Reader: store.ReaderBoss, Pane: "w1:pB"}
	theUser = daemon.BoardCaller{Project: "ha", Reader: store.ReaderUser, Pane: "w1:pD"}
)

func boardOp[T any](t *testing.T, socket, op string, args any) (T, error) {
	t.Helper()
	var out T
	data, err := daemon.Workforce(t.Context(), socket, op, args)
	if err != nil {
		return out, err
	}
	require.NoError(t, json.Unmarshal(data, &out))
	return out, nil
}

func refusedWith(t *testing.T, err error) string {
	t.Helper()
	var re *daemon.RequestError
	require.ErrorAs(t, err, &re)
	return re.Code
}

// TestBoardOpsPlaceTheCallerByTheKernel (A60): a board op is told its caller
// as the kernel knows it, the process that connected, never by its request.
func TestBoardOpsPlaceTheCallerByTheKernel(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no reader of a connection's peer on " + runtime.GOOS)
	}
	var (
		mu   sync.Mutex
		seen []daemon.Peer
	)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), boardStore(t), func(_ context.Context, p daemon.Peer) (daemon.BoardCaller, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, p)
		return theBoss, nil
	})
	_, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 1)
	assert.Equal(t, daemon.Peer{PID: os.Getpid(), UID: uint32(os.Getuid()), Known: true}, seen[0]) //nolint:gosec // G115: a test's uid fits
}

// TestBoardRead (A60, A81): the boss's read is its unread posts, oldest first,
// and board.seen then moves its mark past them; --all is the newest, newest
// first, moving none; a caller
// placed nowhere is refused, and a bad limit too.
func TestBoardRead(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	for _, b := range []string{"one", "two", "three"} {
		boardPost(t, st, "ha", b)
	}
	boardPost(t, st, "web", "not ha's")
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))

	got, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, "ha", got.Project)
	assert.Equal(t, store.ReaderBoss, got.Reader)
	require.Len(t, got.Posts, 2)
	assert.Equal(t, "one", got.Posts[0].Body)
	assert.Equal(t, daemon.BoardPostView{Seq: got.Posts[1].Seq, ID: got.Posts[1].ID, Channel: "team", AuthorKind: "worker", Author: "ha-coder-1", Kind: "post", Body: "two", At: boardNow}, got.Posts[1])
	assert.Equal(t, 1, got.More)
	assert.Zero(t, got.Mark, "the mark before the read")
	assert.Equal(t, got.Posts[1].Seq+1, got.Newest)
	seen, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: got.Posts[1].Seq, BossProject: &got.Project})
	require.NoError(t, err)
	assert.Equal(t, got.Posts[1].Seq, seen.Mark)

	got, err = boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	assert.Len(t, got.Posts, 1, "the default limit takes the rest")
	assert.Equal(t, seen.Mark, got.Mark)

	all, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardRead, daemon.BoardReadRequest{All: true, Limit: 2})
	require.NoError(t, err)
	require.Len(t, all.Posts, 2)
	assert.Equal(t, []string{"three", "two"}, []string{all.Posts[0].Body, all.Posts[1].Body}, "newest first")
	user, err := st.BoardStatus(t.Context(), "ha", store.ReaderUser)
	require.NoError(t, err)
	assert.Equal(t, 3, user.Unread, "the boss's reads leave the user's mark")

	_, err = boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardRead, daemon.BoardReadRequest{All: true, Limit: store.MaxBoardRead + 1})
	assert.Equal(t, "bad_request", refusedWith(t, err))
	_, err = boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardRead, map[string]any{"all": true, "reader": "boss"})
	assert.Equal(t, "bad_request", refusedWith(t, err), "the request cannot say who reads")

	refused, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		return daemon.BoardCaller{}, daemon.ErrNotAllowed
	})
	_, err = boardOp[daemon.BoardReadResult](t, refused, daemon.OpBoardRead, daemon.BoardReadRequest{All: true})
	assert.Equal(t, "not_allowed", refusedWith(t, err))
	cannot, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		return daemon.BoardCaller{}, daemon.ErrCannotPlace
	})
	_, err = boardOp[daemon.BoardReadResult](t, cannot, daemon.OpBoardRead, daemon.BoardReadRequest{All: true})
	assert.Equal(t, "herdr_failed", refusedWith(t, err))
}

// TestBoardReadWithoutAllIsRefused (A81, #271): board.read without all, an
// older command's consuming read, is refused whoever asks, and marks nothing.
func TestBoardReadWithoutAllIsRefused(t *testing.T) {
	t.Parallel()
	st, socket, who, _ := peekBoard(t)
	for _, caller := range []*daemon.BoardCaller{&theBoss, &theUser, nil} {
		who.Store(caller)
		for _, args := range []string{`{}`, `{"limit":2}`, `{"all":false}`} {
			_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardRead, json.RawMessage(args))
			require.Error(t, err, args)
			assert.Equal(t, "bad_request", refusedWith(t, err), args)
		}
	}
	assert.Equal(t, [2]int64{0, 0}, marksOf(t, st), "marks nothing")
}

// TestBoardSeen (A60): board.seen moves the caller's own mark to what it
// showed, only forward and never past the newest post, and answers where the
// caller stands; the user's leaves the boss's mark, and a caller placed
// nowhere moves nothing.
func TestBoardSeen(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	first := boardPost(t, st, "ha", "one")
	boardPost(t, st, "ha", "two")
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theUser))

	got, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: first.Seq})
	require.NoError(t, err)
	assert.Equal(t, daemon.BoardStateResult{Project: "ha", Reader: store.ReaderUser, Mark: first.Seq, Newest: first.Seq + 1, Unread: 1}, got)
	got, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: 1 << 40})
	require.NoError(t, err)
	assert.Equal(t, daemon.BoardStateResult{Project: "ha", Reader: store.ReaderUser, Mark: first.Seq + 1, Newest: first.Seq + 1}, got, "never past the newest post")
	got, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: first.Seq})
	require.NoError(t, err)
	assert.Equal(t, first.Seq+1, got.Mark, "a mark only moves forward")
	boss, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.Equal(t, 2, boss.Unread, "the user's seen leaves the boss's mark")

	_, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: -1})
	assert.Equal(t, "bad_request", refusedWith(t, err))
	_, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, map[string]any{"upto": 1, "reader": "boss"})
	assert.Equal(t, "bad_request", refusedWith(t, err), "the request cannot say who reads")
	refused, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		return daemon.BoardCaller{}, daemon.ErrNotAllowed
	})
	_, err = boardOp[daemon.BoardStateResult](t, refused, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: 1})
	assert.Equal(t, "not_allowed", refusedWith(t, err))
	require.ErrorIs(t, err, daemon.ErrNotAllowed, "a client tells the refusal by its sentinel")
	boss, err = st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.Equal(t, 2, boss.Unread, "a refused caller moves nothing")
}

// TestBoardSeenMarksOnlyTheReaderNamed (A81, #271): the caller's place can
// change between the read and its mark. board.seen names the reader and the
// project the page was printed for, and moves a mark only when the caller is
// still placed as exactly that; otherwise it is refused and no mark moves.
func TestBoardSeenMarksOnlyTheReaderNamed(t *testing.T) {
	t.Parallel()
	webBoss, webUser := theBoss, theUser
	webBoss.Project, webUser.Project = "web", "web"
	readers := map[string]*daemon.BoardCaller{"ha's boss": &theBoss, "ha's user": &theUser, "web's boss": &webBoss, "web's user": &webUser, "a worker": nil}
	for from, printed := range readers {
		if printed == nil {
			continue // a worker is shown no page
		}
		for to, placed := range readers {
			t.Run(from+" then "+to, func(t *testing.T) {
				t.Parallel()
				st, socket, who, _ := peekBoard(t)
				marks := func() map[string]int64 {
					out := map[string]int64{}
					for name, r := range readers {
						if r != nil {
							s, err := st.BoardStatus(t.Context(), r.Project, r.Reader)
							require.NoError(t, err)
							out[name] = s.Mark
						}
					}
					return out
				}
				want := marks()
				who.Store(printed)
				page, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
				require.NoError(t, err)
				last := page.Posts[len(page.Posts)-1].Seq
				who.Store(placed)
				_, err = daemon.Workforce(t.Context(), socket, daemon.OpBoardSeen, seenArgs(page, last))
				if from == to {
					require.NoError(t, err)
					want[from] = last
				} else {
					assert.Error(t, err)
				}
				assert.Equal(t, want, marks())
				if err != nil {
					assert.Equal(t, "not_allowed", refusedWith(t, err))
				}
			})
		}
	}
}

// seenArgs is the board.seen that board read sends once it printed page.
func seenArgs(page daemon.BoardReadResult, upto int64) map[string]any {
	return map[string]any{"upto": upto, page.Reader + "_project": page.Project}
}

// TestBoardWait (A60): a wait answers at once when a post is past its mark,
// else at the next post, whoever makes it through the store; at its
// timeout it says so; a later wait from the same pane ends it; a bad
// timeout or after is refused.
func TestBoardWait(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	inForce := func() bool { return waiting() == 1 }

	type answer struct {
		res daemon.BoardStateResult
		err error
	}
	waitIn := func(req daemon.BoardWaitRequest) <-chan answer {
		ch := make(chan answer, 1)
		go func() {
			var a answer
			a.res, a.err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, req)
			ch <- a
		}()
		return ch
	}

	blocked := waitIn(daemon.BoardWaitRequest{Timeout: time.Minute})
	require.Eventually(t, inForce, 10*time.Second, 5*time.Millisecond, "the wait is in force")
	select {
	case a := <-blocked:
		t.Fatalf("an empty board answered a wait: %+v", a)
	case <-time.After(200 * time.Millisecond):
	}
	boardPost(t, st, "web", "another board's")
	select {
	case a := <-blocked:
		t.Fatalf("another team's post answered the wait: %+v", a)
	case <-time.After(200 * time.Millisecond):
	}
	p := boardPost(t, st, "ha", "wake")
	select {
	case a := <-blocked:
		require.NoError(t, a.err)
		assert.Equal(t, daemon.BoardStateResult{Project: "ha", Reader: store.ReaderBoss, Newest: p.Seq, Unread: 1}, a.res)
	case <-time.After(10 * time.Second):
		t.Fatal("a post did not wake the wait")
	}

	got, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Minute})
	require.NoError(t, err, "an unread post answers at once")
	assert.Equal(t, 1, got.Unread)
	_, err = st.MarkSeen(t.Context(), "ha", store.ReaderBoss, p.Seq)
	require.NoError(t, err)
	got, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: 50 * time.Millisecond})
	require.NoError(t, err)
	assert.True(t, got.TimedOut, "nothing past the mark: the timeout")
	zero := int64(0)
	got, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{After: &zero, Timeout: time.Minute})
	require.NoError(t, err, "past an after behind the mark: at once")
	assert.False(t, got.TimedOut)

	require.Eventually(t, func() bool { return !inForce() }, 10*time.Second, 5*time.Millisecond, "every earlier wait has answered")
	first := waitIn(daemon.BoardWaitRequest{Timeout: time.Minute})
	require.Eventually(t, inForce, 10*time.Second, 5*time.Millisecond, "the first wait is in force before the second starts")
	second := waitIn(daemon.BoardWaitRequest{Timeout: time.Minute})
	select {
	case a := <-first:
		assert.Equal(t, "superseded", refusedWith(t, a.err))
	case <-time.After(10 * time.Second):
		t.Fatal("a second wait from the pane did not end the first")
	}
	boardPost(t, st, "ha", "for the second")
	select {
	case a := <-second:
		require.NoError(t, a.err)
	case <-time.After(10 * time.Second):
		t.Fatal("the second wait was not woken")
	}

	for _, req := range []daemon.BoardWaitRequest{{Timeout: daemon.MaxBoardWait + time.Second}, {Timeout: -time.Second}, {After: new(int64(-1))}} {
		_, err = boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, req)
		assert.Equal(t, "bad_request", refusedWith(t, err), "%+v", req)
	}
}

// TestBoardWaitEndsWhenTheDaemonStops (A60): a stop ends a blocked wait at
// once, told daemon_gone, and the stop does not wait out its timeout.
func TestBoardWaitEndsWhenTheDaemonStops(t *testing.T) {
	t.Parallel()
	socket, stop, waiting := daemon.ServeBoard(t, shortDir(t), boardStore(t), as(theBoss))
	done := make(chan error, 1)
	go func() {
		_, err := daemon.Workforce(context.Background(), socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: daemon.MaxBoardWait})
		done <- err
	}()
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond, "the wait is in force before the stop")
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the stop waited on the board wait")
	}
	select {
	case err := <-done:
		assert.Equal(t, "daemon_gone", refusedWith(t, err))
	case <-time.After(10 * time.Second):
		t.Fatal("the wait was not ended")
	}

	// A stop that lands before the wait's first read of the board is the
	// daemon stopping too, never a failed store.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := daemon.WaitOn(ctx, boardStore(t), as(theBoss), daemon.BoardWaitRequest{Timeout: time.Minute})
	require.ErrorIs(t, err, daemon.ErrStopping)
}

// TestBoardBudgets: each board op's budget, which both the server and its
// client read; a wait gets its timeout and an exchange.
func TestBoardBudgets(t *testing.T) {
	t.Parallel()
	assert.Equal(t, daemon.BoardBudget, daemon.OpBudget(daemon.OpBoardRead, nil))
	assert.Equal(t, daemon.BoardBudget, daemon.OpBudget(daemon.OpBoardSeen, nil))
	assert.Equal(t, daemon.DefaultBoardWait+daemon.IOTimeout, daemon.OpBudget(daemon.OpBoardWait, nil))
	assert.Equal(t, 90*time.Second+daemon.IOTimeout, daemon.OpBudget(daemon.OpBoardWait, json.RawMessage(`{"timeout":90000000000}`)))
	assert.Equal(t, daemon.DefaultBoardWait+daemon.IOTimeout, daemon.OpBudget(daemon.OpBoardWait, json.RawMessage(`{"timeout":-1}`)), "a refused timeout gets the default's")
}

// paneOf is pane.list's entry for a pane in tab.
func paneOf(id, tab string) map[string]any {
	return map[string]any{"pane_id": id, "workspace_id": "w1", "tab_id": tab, "terminal_id": "term_" + id}
}

// The poll and pane.get agree on the terminals in the placement fixtures.
func placeTerminals() map[string]string {
	terminals := make(map[string]string)
	for _, id := range []string{"w1:pB", "w1:pD", "w1:pE", "w1:pF", "w1:pS", "w1:p2", "w1:pX"} {
		terminals[id] = "term_" + id
	}
	return terminals
}

func placedPane(r herdrtest.Request, tab string) herdrtest.Reply {
	var params struct {
		PaneID string `json:"pane_id"`
	}
	_ = json.Unmarshal(r.Params, &params)
	return herdrtest.Reply{Result: map[string]any{"type": "pane_info", "pane": paneOf(params.PaneID, tab)}}
}

// placeHerdr is a herdr whose panes run the processes procs gives them: a
// shell pid and foreground argv by pane. failing fails every process read.
func placeHerdr(t *testing.T, failing bool) herdr.Client {
	t.Helper()
	panes := []map[string]any{paneOf("w1:pB", "t1"), paneOf("w1:pD", "t1"), paneOf("w1:pE", "t1"), paneOf("w1:pF", "t1"), paneOf("w1:p2", "t2"), paneOf("w1:pX", "t2"), paneOf("w1:pS", "t1")}
	shells := map[string]uint32{"w1:pB": 100, "w1:pD": 200, "w1:pE": 500, "w1:pF": 600, "w1:p2": 300, "w1:pX": 400, "w1:pS": 700}
	dashboard := []string{"bin/herdr-agentisan", "dashboard"}
	// pE runs another of the plugin's commands, pF another program's
	// dashboard: neither is the plugin's dashboard. The model below leaves
	// them out of the boss's place, as the tabs resolver leaves out only the
	// dashboard's split, so they stand for that split running something else.
	argv := map[string][]string{"w1:pD": dashboard, "w1:pE": {"/opt/bin/herdr-agentisan", "board", "read"}, "w1:pF": {"other-tool", "dashboard"}, "w1:pX": dashboard, "w1:pS": dashboard}
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		switch r.Method {
		case "pane.get":
			return placedPane(r, "t1")
		case "pane.list":
			return herdrtest.Reply{Result: map[string]any{"type": "pane_list", "panes": panes}}
		case "pane.process_info":
			if failing {
				return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "server_unavailable", Message: "busy"}}
			}
			var params struct {
				PaneID string `json:"pane_id"`
			}
			_ = json.Unmarshal(r.Params, &params)
			procs := []map[string]any{}
			if a, ok := argv[params.PaneID]; ok {
				procs = append(procs, map[string]any{"pid": shells[params.PaneID], "name": a[0], "argv": a})
			}
			return herdrtest.Reply{Result: map[string]any{"type": "pane_process_info", "process_info": map[string]any{
				"pane_id": params.PaneID, "shell_pid": shells[params.PaneID], "foreground_process_group_id": 0, "foreground_processes": procs,
			}}}
		}
		return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "unknown_method", Message: r.Method}}
	})
	return herdr.Client{SocketPath: srv.Path}
}

// boardProcs is a process table: each pid's parent and start, a parent always
// starting first.
var boardProcs = map[int]report.Stat{
	100: {PPID: 1, Start: 10}, 101: {PPID: 100, Start: 50},
	200: {PPID: 1, Start: 20},
	300: {PPID: 1, Start: 30}, 301: {PPID: 300, Start: 70},
	400: {PPID: 1, Start: 40}, 401: {PPID: 400, Start: 80},
	500: {PPID: 1, Start: 45}, 501: {PPID: 500, Start: 85},
	600: {PPID: 1, Start: 46}, 601: {PPID: 600, Start: 86},
	700: {PPID: 1, Start: 47},
	999: {PPID: 1, Start: 90},
}

func boardStat(pid int) (report.Stat, error) {
	s, ok := boardProcs[pid]
	if !ok {
		return report.Stat{}, errors.New("no such process")
	}
	return s, nil
}

// TestPlaceBoardCaller (A60): a caller whose process runs in its team's
// boss place reads as the boss; one in the dashboard in the boss's tab as
// the user; any other is not allowed, a worker, an orphan, a dashboard in a
// worker's tab, a pane of the boss's tab left out of the boss's place (the
// dashboard's split) that runs no plugin dashboard, another user, or one the
// kernel told nothing of, and the check fails closed.
func TestPlaceBoardCaller(t *testing.T) {
	t.Parallel()
	model := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{
		Name: "ha",
		// w1:pS is an unlabelled split in the boss's tab, so the tabs
		// resolver includes it among the boss's panes.
		Boss: []team.Worker{
			{ID: "ha-boss", Pane: team.Pane{ID: "w1:pB", TabID: "t1", Name: "ha-boss"}},
			{ID: "w1:pS", Pane: team.Pane{ID: "w1:pS", TabID: "t1"}},
		},
		Groups: []team.Group{{Name: "coder", Workers: []team.Worker{{ID: "w1:p2", Pane: team.Pane{ID: "w1:p2", TabID: "t2"}}}}},
	}}}
	view := func() (*team.Model, map[string]string) { return model, map[string]string{"ha": "ha-boss"} }
	uid := os.Getuid()
	place := daemon.PlaceBoardCaller(view, placeHerdr(t, false), boardStat, uid)
	me := func(pid int) daemon.Peer { return daemon.Peer{PID: pid, UID: uint32(uid), Known: true} } //nolint:gosec // G115: a test's uid fits

	tests := map[string]struct {
		peer daemon.Peer
		want daemon.BoardCaller
	}{
		"a command the boss runs":       {me(101), theBoss},
		"the dashboard in the boss tab": {me(200), daemon.BoardCaller{Project: "ha", Reader: store.ReaderUser, Pane: "w1:pD"}},
		"a dashboard in the boss place": {me(700), daemon.BoardCaller{Project: "ha", Reader: store.ReaderUser, Pane: "w1:pS"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := place(t.Context(), tc.peer)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	refused := map[string]daemon.Peer{
		"a worker":                      me(301),
		"a dashboard in a worker's tab": me(401),
		"another of the plugin's commands in the dashboard's split": me(501),
		"another program's dashboard in the dashboard's split":      me(601),
		"an orphan":                      me(999),
		"a process that is gone":         me(12345),
		"another user":                   {PID: 101, UID: uint32(uid) + 1, Known: true}, //nolint:gosec // G115: a test's uid fits
		"one the kernel told nothing of": {PID: 101, UID: uint32(uid)},                  //nolint:gosec // G115: a test's uid fits
	}
	for name, peer := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := place(t.Context(), peer)
			require.ErrorIs(t, err, daemon.ErrNotAllowed)
		})
	}

	_, err := daemon.PlaceBoardCaller(view, placeHerdr(t, false), nil, uid)(t.Context(), me(101))
	require.ErrorIs(t, err, daemon.ErrNotAllowed, "no process table to read")
	_, err = daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return nil, nil }, placeHerdr(t, false), boardStat, uid)(t.Context(), me(101))
	require.ErrorIs(t, err, daemon.ErrNotReady, "before the first poll's model")
	_, err = daemon.PlaceBoardCaller(view, placeHerdr(t, true), boardStat, uid)(t.Context(), me(101))
	require.ErrorIs(t, err, daemon.ErrCannotPlace, "herdr failing is not a refusal of the caller")

	for name, unproven := range map[string]func(){
		"the rows are unread": func() { model.WorkerRowsUnread, model.MaybeWorker = true, nil },
		"the panes may be a worker's (#370)": func() {
			model.WorkerRowsUnread, model.MaybeWorker = false, map[string]bool{"w1:pB": true, "w1:pS": true}
		},
	} {
		unproven()
		_, err = place(t.Context(), me(101))
		require.ErrorIs(t, err, daemon.ErrNotReady, "%s: no boss access", name)
		for _, pid := range []int{200, 700} {
			got, err := place(t.Context(), me(pid))
			require.NoError(t, err, name)
			assert.Equal(t, store.ReaderUser, got.Reader, name)
		}
	}
	model.WorkerRowsUnread, model.MaybeWorker = false, map[string]bool{"w1:pS": true}
	got, err := place(t.Context(), me(101))
	require.NoError(t, err, "another pane's mark")
	assert.Equal(t, theBoss, got)
}

// Start each call only after placing its predecessor, so pane order is fixed.
func boardWaiters(t *testing.T) (*store.Store, func(daemon.BoardCaller) <-chan error, func() int) {
	t.Helper()
	st := boardStore(t)
	callers := make(chan daemon.BoardCaller, 1)
	var placed sync.Map // each request's caller, for when it is placed again
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
		if who, ok := placed.Load(daemon.BoardRequest(ctx)); ok {
			return who.(daemon.BoardCaller), nil
		}
		who := <-callers
		placed.Store(daemon.BoardRequest(ctx), who)
		return who, nil
	})
	return st, func(who daemon.BoardCaller) <-chan error {
		callers <- who
		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			_, err := daemon.Workforce(ctx, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Minute})
			done <- err
		}()
		return done
	}, waiting
}

func TestBoardWaitSupersedesBossAcrossSplits(t *testing.T) {
	t.Parallel()
	st, wait, waiting := boardWaiters(t)
	first := wait(theBoss)
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond)
	split := theBoss
	split.Pane = "w1:pS"
	second := wait(split)
	select {
	case err := <-first:
		require.Equal(t, "superseded", refusedWith(t, err))
	case <-time.After(5 * time.Second):
		t.Fatal("the first boss wait survived a wait from its split")
	}
	require.Equal(t, 1, waiting(), "the first wait must leave its replacement registered")
	boardPost(t, st, theBoss.Project, "wake the split")
	require.NoError(t, <-second)
}

func TestBoardWaitKeepsUserAndOtherProjectsIndependent(t *testing.T) {
	t.Parallel()
	st, wait, waiting := boardWaiters(t)
	var results []<-chan error
	for _, who := range []daemon.BoardCaller{
		theBoss, theUser,
		{Project: "ha", Reader: store.ReaderUser, Pane: "w1:pE"},
		{Project: "web", Reader: store.ReaderBoss, Pane: "w9:p1"},
	} {
		results = append(results, wait(who))
		require.Eventually(t, func() bool { return waiting() == len(results) }, 10*time.Second, 5*time.Millisecond)
	}
	boardPost(t, st, "ha", "ha only")
	boardPost(t, st, "web", "web only")
	for _, result := range results {
		require.NoError(t, <-result)
	}
}

// TestBoardWaitsNeverStack (A60, QA #133 F3): each later wait from the same
// pane ends the one in force, however many times: a superseded wait leaving
// never forgets the wait that replaced it.
func TestBoardWaitsNeverStack(t *testing.T) {
	t.Parallel()
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), boardStore(t), as(theBoss))
	ask := func() <-chan error {
		ch := make(chan error, 1)
		go func() {
			_, err := daemon.Workforce(context.Background(), socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Minute})
			ch <- err
		}()
		return ch
	}
	superseded := func(ch <-chan error, what string) {
		select {
		case err := <-ch:
			assert.Equal(t, "superseded", refusedWith(t, err), what)
		case <-time.After(10 * time.Second):
			t.Fatal(what + ": not superseded, so waits stacked")
		}
	}
	a := ask()
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond)
	b := ask()
	superseded(a, "B ends A")
	// A has left; B must still be the wait in force, so C ends it.
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond)
	c := ask()
	superseded(b, "C ends B")
	d := ask()
	superseded(c, "D ends C")
	_ = d
}

// TestBoardReadAsTheUser (A60, A81, QA #133 F4): the user reads with its own
// mark: the boss's read left the user's posts unread, and marking the user's
// read moves only the user's mark.
func TestBoardReadAsTheUser(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	boardPost(t, st, "ha", "one")
	two := boardPost(t, st, "ha", "two")
	_, err := st.MarkSeen(t.Context(), "ha", store.ReaderBoss, two.Seq-1)
	require.NoError(t, err)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theUser))

	got, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	assert.Equal(t, store.ReaderUser, got.Reader)
	assert.Len(t, got.Posts, 2, "the boss's read left the user's two unread")
	user, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardSeen, daemon.BoardSeenRequest{Upto: two.Seq})
	require.NoError(t, err)
	assert.Zero(t, user.Unread)
	assert.Equal(t, [2]int64{two.Seq - 1, two.Seq}, marksOf(t, st), "the user's read leaves the boss's mark")
}

// TestBoardWaitIsOnTheCallersTeam (A60, QA #133 F4): a wait answers a post on
// its own team's board, whichever team that is, and never another team's.
func TestBoardWaitIsOnTheCallersTeam(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	web := daemon.BoardCaller{Project: "web", Reader: store.ReaderBoss, Pane: "w9:p1"}
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, as(web))
	done := make(chan daemon.BoardStateResult, 1)
	go func() {
		r, _ := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Minute})
		done <- r
	}()
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond)
	boardPost(t, st, "ha", "not web's")
	select {
	case r := <-done:
		t.Fatalf("ha's post ended web's wait: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	p := boardPost(t, st, "web", "web's")
	select {
	case r := <-done:
		assert.Equal(t, "web", r.Project)
		assert.Equal(t, p.Seq, r.Newest)
	case <-time.After(10 * time.Second):
		t.Fatal("web's post did not end web's wait")
	}
}

// edgeHerdr is a herdr with the boss's pane w1:pB and a second pane w1:pD,
// both in tab, w1:pD's foreground running argv as pid 200.
func edgeHerdr(t *testing.T, tab string, argv []string) herdr.Client {
	t.Helper()
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		switch r.Method {
		case "pane.get":
			return placedPane(r, tab)
		case "pane.list":
			return herdrtest.Reply{Result: map[string]any{"type": "pane_list", "panes": []map[string]any{
				paneOf("w1:pB", tab),
				paneOf("w1:pD", tab),
			}}}
		case "pane.process_info":
			var params struct {
				PaneID string `json:"pane_id"`
			}
			_ = json.Unmarshal(r.Params, &params)
			procs, shell := []map[string]any{}, 100
			if params.PaneID == "w1:pD" {
				shell = 200
				procs = append(procs, map[string]any{"pid": 200, "name": argv[0], "argv": argv})
			}
			return herdrtest.Reply{Result: map[string]any{"type": "pane_process_info", "process_info": map[string]any{
				"pane_id": params.PaneID, "shell_pid": shell, "foreground_process_group_id": 0, "foreground_processes": procs,
			}}}
		}
		return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "unknown_method", Message: r.Method}}
	})
	return herdr.Client{SocketPath: srv.Path}
}

// TestPlaceBoardCallerEdges (A60, QA #133 F4): a foreground of the plugin's
// binary alone is no dashboard, and is refused rather than read past its end;
// a boss whose pane shows no tab matches no pane by tab.
func TestPlaceBoardCallerEdges(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	me := daemon.Peer{PID: 200, UID: uint32(uid), Known: true} //nolint:gosec // G115: a test's uid fits
	bossIn := func(tab string) func() (*team.Model, map[string]string) {
		m := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{{ID: "ha-boss", Pane: team.Pane{ID: "w1:pB", TabID: tab}}}}}}
		return func() (*team.Model, map[string]string) { return m, nil }
	}
	dashboard := []string{"herdr-agentisan", "dashboard"}

	_, err := daemon.PlaceBoardCaller(bossIn("t1"), edgeHerdr(t, "t1", []string{"herdr-agentisan"}), boardStat, uid)(t.Context(), me)
	require.ErrorIs(t, err, daemon.ErrNotAllowed, "the binary alone is no dashboard")
	got, err := daemon.PlaceBoardCaller(bossIn("t1"), edgeHerdr(t, "t1", dashboard), boardStat, uid)(t.Context(), me)
	require.NoError(t, err, "the dashboard in the boss's tab")
	assert.Equal(t, daemon.BoardCaller{Project: "ha", Reader: store.ReaderUser, Pane: "w1:pD"}, got)
	_, err = daemon.PlaceBoardCaller(bossIn(""), edgeHerdr(t, "", dashboard), boardStat, uid)(t.Context(), me)
	require.ErrorIs(t, err, daemon.ErrNotAllowed, "a boss that shows no tab matches no pane by tab")
}

func TestBoardPeekFromSecondBossSplitLeavesOutgoingUnread(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	p := boardPost(t, st, "ha", "keep")
	model := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{
		{Pane: team.Pane{ID: "w1:pB", TabID: "t1"}},
		{Pane: team.Pane{ID: "w1:pE", TabID: "t1"}},
	}}}}
	view := func() (*team.Model, map[string]string) { return model, nil }
	place := daemon.PlaceBoardCaller(view, placeHerdr(t, false), boardStat, 42)
	var pid atomic.Int32
	pid.Store(101)
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
		return place(ctx, daemon.Peer{Known: true, UID: 42, PID: int(pid.Load())})
	})
	done := make(chan error, 1)
	go func() {
		_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, daemon.BoardWaitRequest{After: &p.Seq})
		done <- err
	}()
	require.Eventually(t, func() bool { return waiting() == 1 }, 5*time.Second, time.Millisecond)
	for id, reader := range map[int32]string{101: store.ReaderBoss, 501: store.ReaderBoss, 200: store.ReaderUser} {
		pid.Store(id)
		got, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", map[string]int{"after": 0})
		require.NoError(t, err)
		assert.Equal(t, reader, got.Reader)
		assert.Equal(t, "ha", got.Project)
		require.Len(t, got.Posts, 1)
		assert.Equal(t, p.Seq, got.Posts[0].Seq)
		assert.Equal(t, 1, waiting())
	}
	pid.Store(301)
	_, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", map[string]int{"after": 0})
	assert.Equal(t, "not_allowed", refusedWith(t, err))
	pid.Store(101)
	for _, bad := range []string{`{"after":-1}`, `{"after":0,"limit":0}`, `{"after":0,"limit":201}`, `{"after":0,"reader":"boss"}`} {
		_, err := daemon.Workforce(t.Context(), socket, "board.peek", json.RawMessage(bad))
		assert.Equal(t, "bad_request", refusedWith(t, err), bad)
	}
	read, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	require.Len(t, read.Posts, 1)
	assert.Equal(t, p.Seq, read.Posts[0].Seq)
	user, err := st.BoardStatus(t.Context(), "ha", store.ReaderUser)
	require.NoError(t, err)
	assert.Zero(t, user.Mark)
	boardPost(t, st, "ha", "wake")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("peek disturbed the wait")
	}
}

func TestBoardPeekLargeEscapedReply(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	body := strings.Repeat("<", 8192)
	for range 200 {
		boardPost(t, st, "ha", body)
	}
	assert.Equal(t, daemon.BoardBudget, daemon.OpBudget("board.peek", nil))
	page, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", map[string]int{"after": 0})
	require.NoError(t, err)
	require.Len(t, page.Posts, 50)
	all, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", map[string]int{"after": 0, "limit": 200})
	require.NoError(t, err)
	require.Len(t, all.Posts, 200)
	assert.Equal(t, body, all.Posts[199].Body)
	next, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", daemon.BoardPeekRequest{After: &page.Posts[49].Seq, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, all.Posts[50:51], next.Posts)
	empty, err := boardOp[daemon.BoardReadResult](t, socket, "board.peek", daemon.BoardPeekRequest{After: &all.Posts[199].Seq, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []daemon.BoardPostView{}, empty.Posts)
}

type filteredPage struct {
	Project  string
	Mark     int64
	Unread   int
	TimedOut bool `json:"timed_out"`
	Posts    []daemon.BoardPostView
	Through  int64
	More     *int
}

func quietPost(t *testing.T, st *store.Store) store.BoardPost {
	t.Helper()
	p, err := st.Post(t.Context(), store.BoardPost{Project: "ha", Channel: store.ChannelDaemon, Author: store.Daemon, Kind: "ci_passed", Body: "ok", At: boardNow})
	require.NoError(t, err)
	return p
}

func skipWait(timeout time.Duration) map[string]any {
	return map[string]any{"skip": []string{"ci_passed", "approved"}, "timeout": timeout}
}

func TestFilteredWaitPreservesReview(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	p, err := st.Post(t.Context(), store.BoardPost{
		Project: "ha", Channel: store.ChannelDaemon, Author: store.Daemon, Kind: "turn_ended", At: boardNow,
		Body: "ha-review-1 finished a turn · ctx 44% · #104 · review #104 at 6bd6af9: 1 findings (P0 0, P1 1)",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), p.Seq)

	// The old example must fail without silently consuming the only report.
	old := map[string]any{"skip": []string{"turn_ended", "ci_passed", "approved", "ctx_soft"}, "timeout": time.Second}
	res, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, old)
	if assert.Error(t, err, "unsafe wait returned %+v", res) {
		assert.Equal(t, "bad_request", refusedWith(t, err))
	}
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	assert.False(t, got.TimedOut)
	assert.Equal(t, p.Seq, got.Through)
	require.NotNil(t, got.More)
	assert.Zero(t, *got.More)
	for _, reader := range []string{store.ReaderBoss, store.ReaderUser} {
		state, err := st.BoardStatus(t.Context(), "ha", reader)
		require.NoError(t, err)
		assert.Zero(t, state.Mark, reader)
	}
	require.Len(t, got.Posts, 1)
	assert.Equal(t, p.ID, got.Posts[0].ID)
	assert.Equal(t, p.Body, got.Posts[0].Body)
	plain, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Second})
	require.NoError(t, err)
	assert.Equal(t, 1, plain.Unread)
	read, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
	require.NoError(t, err)
	assert.Equal(t, got.Posts, read.Posts)
}

func TestBoardWaitRejectsTextBeforeReplacingWait(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	done := make(chan error, 1)
	ctx := t.Context()
	go func() {
		_, err := daemon.Workforce(ctx, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Minute})
		done <- err
	}()
	require.Eventually(t, func() bool { return waiting() == 1 }, 10*time.Second, 5*time.Millisecond)
	for _, kinds := range [][]string{{"turn_ended"}, {"ctx_soft"}, {"approved", "turn_ended"}, {"ci_passed", "ctx_soft"}} {
		args := map[string]any{"skip": kinds, "timeout": 100 * time.Millisecond}
		_, err := daemon.Workforce(ctx, socket, daemon.OpBoardWait, args)
		if assert.Error(t, err, kinds) {
			assert.Equal(t, "bad_request", refusedWith(t, err))
		}
	}
	boardPost(t, st, "ha", "wake")
	require.NoError(t, <-done)
}

func TestFilteredWaitKeepsWorkerText(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	var want []string
	var last store.BoardPost
	for _, row := range []struct{ kind, body string }{
		{"ci_passed", "CI passed"},
		{"turn_ended", "review #104 at 6bd6af9: no findings"},
		{"turn_ended", "review #104 at 6bd6af9: 1 findings (P0 1, P1 0)"},
		{"turn_ended", "review #104 at 6bd6af9: 2 findings (P0 0, P1 2)"},
		{"ctx_soft", "please confirm the base"},
		{"approved", "thumbs up"},
	} {
		p, err := st.Post(t.Context(), store.BoardPost{Project: "ha", Channel: store.ChannelDaemon, Author: store.Daemon, Kind: row.kind, Body: row.body, At: boardNow})
		require.NoError(t, err)
		if row.kind == "turn_ended" || row.kind == "ctx_soft" {
			want = append(want, row.body)
		}
		last = p
	}
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	assert.Equal(t, last.Seq, got.Through)
	require.Len(t, got.Posts, len(want))
	for i, body := range want {
		assert.Equal(t, body, got.Posts[i].Body)
	}
}

func TestBoardWaitSkipReturnsOnlyActionablePosts(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	quietPost(t, st)
	a := boardPost(t, st, "ha", "ask")
	b := boardPost(t, st, "ha", "next")
	last := quietPost(t, st)
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	require.Len(t, got.Posts, 2)
	assert.Equal(t, a.ID, got.Posts[0].ID)
	assert.Equal(t, b.Body, got.Posts[1].Body)
	assert.Equal(t, last.Seq, got.Through)
	assert.Equal(t, 4, got.Unread)
	require.NotNil(t, got.More)
	assert.Zero(t, *got.More)
	state, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.Zero(t, state.Mark)
}

func TestBoardWaitSkipAdvancesQuietPagesWithoutWaking(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	last := quietPost(t, st)
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(200*time.Millisecond))
	require.NoError(t, err)
	assert.True(t, got.TimedOut)
	assert.Empty(t, got.Posts)
	assert.Equal(t, last.Seq, got.Mark)
	assert.Zero(t, got.Unread)
	user, err := st.BoardStatus(t.Context(), "ha", store.ReaderUser)
	require.NoError(t, err)
	assert.Zero(t, user.Mark)
	all, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardRead, daemon.BoardReadRequest{All: true})
	require.NoError(t, err)
	require.Len(t, all.Posts, 1)
	assert.Equal(t, last.ID, all.Posts[0].ID)
}

func TestBoardWaitRejectsUnsafeFilters(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	boardPost(t, st, "ha", "wake")
	for _, args := range []map[string]any{
		{"skip": []string{"ci_passed"}, "after": 0},
		{"skip": []string{"ctx_hard"}},
		{"skip": []string{"ctx_ceiling"}},
		{"skip": []string{"approved", "approved"}},
		{"skip": []string{"future"}},
	} {
		_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, args)
		assert.Equal(t, "bad_request", refusedWith(t, err))
	}
}

func TestBoardWaitWorkerCannotReadMatches(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	boardPost(t, st, "ha", "wake")
	for _, place := range []func(context.Context, daemon.Peer) (daemon.BoardCaller, error){
		as(theUser), func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
			return daemon.BoardCaller{}, daemon.ErrNotAllowed
		},
	} {
		socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, place)
		_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, skipWait(time.Second))
		assert.Equal(t, "not_allowed", refusedWith(t, err))
	}
}

func TestFilteredWaitMixedPageKeepsEveryHit(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	p := store.BoardPost{Project: "ha", Channel: store.ChannelDaemon, Author: store.Daemon, Kind: "ci_passed", At: boardNow, Body: strings.Repeat("a", store.MaxBody+1)}
	_, err := st.PostAll(t.Context(), []store.BoardPost{p})
	require.NoError(t, err)
	p.Body = "team"
	p.Channel = store.ChannelTeam
	_, err = st.Post(t.Context(), p)
	require.NoError(t, err)
	p.Author, p.Channel = store.Address{Kind: store.KindWorker, ID: "w"}, store.ChannelDaemon
	_, err = st.Post(t.Context(), p)
	require.NoError(t, err)
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	require.Len(t, got.Posts, 4)
	assert.True(t, strings.HasPrefix(got.Posts[0].Body, "(part 1 of 2) "))
	assert.True(t, strings.HasPrefix(got.Posts[1].Body, "(part 2 of 2) "))
}

func TestFilteredWaitFindsHitAfter401RoutinePosts(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	batch := make([]store.BoardPost, 401)
	for i := range batch {
		batch[i] = store.BoardPost{Project: "ha", Channel: store.ChannelDaemon, Author: store.Daemon, Kind: "ci_passed", At: boardNow, Body: "ok"}
	}
	for len(batch) > 0 {
		n := min(len(batch), 100)
		_, err := st.PostAll(t.Context(), batch[:n])
		require.NoError(t, err)
		batch = batch[n:]
	}
	hit := boardPost(t, st, "ha", "stop")
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(4*time.Second))
	require.NoError(t, err)
	require.Len(t, got.Posts, 1)
	assert.Equal(t, hit.ID, got.Posts[0].ID)
	assert.Equal(t, int64(400), got.Mark)
	assert.Equal(t, 2, got.Unread)
}

func TestFilteredWaitAppendBeforeSeenSurvives(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	boardPost(t, st, "ha", "one")
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	next := boardPost(t, st, "ha", "two")
	_, err = daemon.Workforce(t.Context(), socket, daemon.OpBoardSeen, map[string]any{"upto": got.Through, "boss_project": got.Project})
	require.NoError(t, err)
	got, err = boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(time.Second))
	require.NoError(t, err)
	require.Len(t, got.Posts, 1)
	assert.Equal(t, next.ID, got.Posts[0].ID)
}

func TestWaitSeenRejectsChangedPlacement(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	for _, who := range []daemon.BoardCaller{theUser, {Reader: store.ReaderBoss, Project: "web"}} {
		post := boardPost(t, st, who.Project, "stop")
		socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(who))
		_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardSeen, map[string]any{"upto": post.Seq, "boss_project": "ha"})
		assert.Equal(t, "not_allowed", refusedWith(t, err))
		state, err := st.BoardStatus(t.Context(), who.Project, who.Reader)
		require.NoError(t, err)
		assert.Zero(t, state.Mark)
	}
}

func TestFilteredWaitStopsWithDaemon(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"stop", "supersede", "post"} {
		t.Run(end, func(t *testing.T) {
			st := boardStore(t)
			socket, stop, waiting := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
			q := quietPost(t, st)
			done := make(chan error, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			go func() {
				_, err := daemon.Workforce(ctx, socket, daemon.OpBoardWait, skipWait(time.Minute))
				done <- err
			}()
			require.Eventually(t, func() bool {
				state, err := st.BoardStatus(ctx, "ha", store.ReaderBoss)
				return err == nil && state.Mark == q.Seq && waiting() == 1
			}, 3*time.Second, 5*time.Millisecond)
			boardPost(t, st, "web", "elsewhere")
			switch end {
			case "stop":
				stop()
				assert.Equal(t, "daemon_gone", refusedWith(t, <-done))
			case "supersede":
				_, err := daemon.Workforce(ctx, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{After: new(int64)})
				require.NoError(t, err)
				assert.Equal(t, "superseded", refusedWith(t, <-done))
			case "post":
				boardPost(t, st, "ha", "wake now")
				require.NoError(t, <-done)
			}
		})
	}
}
