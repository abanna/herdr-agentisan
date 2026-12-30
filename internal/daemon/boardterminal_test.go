package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// One poll sees ha. The next workspace has the very same pane and tab IDs,
// including the dashboard split, but neither terminal belongs to ha (#427).
func TestBoardTerminalReplacement(t *testing.T) {
	t.Parallel()
	th := startTeamHerdr(t, nil, nil, nil)
	withTeam(th)
	const boss, dash = "w14:p1", "w14:p3"
	layout := func(project string) {
		th.relabel("w14", project)
		th.mu.Lock()
		defer th.mu.Unlock()
		th.tabs = []map[string]any{{"tab_id": "w14:t1", "workspace_id": "w14", "label": project + "-boss"}}
		th.panes = []map[string]any{
			{"pane_id": boss, "workspace_id": "w14", "tab_id": "w14:t1", "terminal_id": project + "_boss"},
			{"pane_id": dash, "workspace_id": "w14", "tab_id": "w14:t1", "terminal_id": project + "_dash", "label": project + "-dashboard"},
		}
		th.procs = map[string][]map[string]any{dash: {{"pid": os.Getpid(), "name": "herdr-agentisan", "argv": []string{"herdr-agentisan", "dashboard"}}}}
	}
	layout("ha")
	asSender(th, boss)
	dir := shortDir(t)
	cfg := "[projects.ha]\nrepo = \"/x\"\nshort = \"ha\"\nlayout = \"tabs\"\n" + quietNotices +
		"[projects.bb]\nrepo = \"/y\"\nshort = \"bb\"\nlayout = \"tabs\"\n"
	o := teamOpts(t, dir, th, configDir(t, cfg))
	o.Poll = time.Hour
	sock := socketPath(t, dir, th.path)
	r := serving(t, o, th.fakeHerdr)
	st := stateStore(t, dir, th)
	post, err := st.Post(t.Context(), store.BoardPost{Project: "ha", Channel: store.ChannelTeam, Author: store.Address{Kind: store.KindWorker, ID: "ha-coder-1"}, Kind: "post", Body: "ha only", At: time.Now()})
	require.NoError(t, err)
	read := readsOnce(t, sock)
	require.True(t, read.OK, "%+v", read.Error)
	require.Contains(t, string(read.Data), "ha only")
	refused := func(line string) {
		t.Helper()
		got := decodeReply(t, askLine(t, sock, line))
		assert.Empty(t, string(got.Data), line)
		if assert.NotNil(t, got.Error, line) {
			assert.Equal(t, "not_ready", got.Error.Code, line)
		}
	}
	const peek = `{"v":1,"op":"board.peek","args":{}}`
	th.setPanes(nil) // the process probe still answers but pane.get cannot
	refused(peek)
	layout("bb")
	for _, line := range []string{
		`{"v":1,"op":"board.read","args":{"all":true}}`, peek,
		`{"v":1,"op":"board.wait","args":{"timeout":100000000}}`,
		`{"v":1,"op":"board.wait","args":{"skip":[],"timeout":100000000}}`,
		fmt.Sprintf(`{"v":1,"op":"board.seen","args":{"upto":%d,"boss_project":"ha"}}`, post.Seq),
	} {
		refused(line)
	}
	asSender(th, "")
	th.setShell(dash, uint32(os.Getpid()), false) //nolint:gosec // G115: a pid fits
	refused(peek)
	refused(fmt.Sprintf(`{"v":1,"op":"board.seen","args":{"upto":%d,"user_project":"ha"}}`, post.Seq))
	stop(t, r)
	th.setShell(dash, 0, false)
	asSender(th, boss)
	serving(t, restarted(o), th.fakeHerdr)
	got := readsOnce(t, sock)
	require.True(t, got.OK, "%+v", got.Error)
	assert.Contains(t, string(got.Data), `"project":"bb"`)
	assert.NotContains(t, string(got.Data), "ha only")
	for _, reader := range []string{store.ReaderBoss, store.ReaderUser} {
		state, err := st.BoardStatus(t.Context(), "ha", reader)
		require.NoError(t, err)
		assert.Zero(t, state.Mark)
		assert.Equal(t, post.Seq, state.Newest)
		assert.Equal(t, 1, state.Unread)
	}
}

func TestBoardTerminalRenewal(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	asSender(th, "w14:p1")
	dir := shortDir(t)
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	require.True(t, readsOnce(t, sock).OK)
	// Admit exactly one more poll after renewal.
	held, next, done := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	defer close(done)
	th.mu.Lock()
	th.onCall = func(method string) {
		if method == "pane.list" {
			select {
			case held <- struct{}{}:
			default:
			}
			select {
			case <-next:
			case <-done:
			}
		}
	}
	th.mu.Unlock()
	select {
	case <-held:
	case <-time.After(ready):
		t.Fatal("no poll to hold")
	}
	th.setPane("w14:p1", "terminal_id", "renewed")
	got := decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.peek","args":{}}`))
	if assert.NotNil(t, got.Error) {
		assert.Equal(t, "not_ready", got.Error.Code)
	}
	select {
	case next <- struct{}{}:
	case <-time.After(ready):
		t.Fatal("no second poll")
	}
	require.True(t, readsOnce(t, sock).OK)
}

func terminalPlacement(t *testing.T) (*teamHerdr, func(context.Context, daemon.Peer) (daemon.BoardCaller, error)) {
	t.Helper()
	th := startTeamHerdr(t, nil, nil, nil)
	withTeam(th)
	th.setShell("w14:p1", 100, false)
	m := &team.Model{
		PaneTerminals: map[string]string{"w14:p1": "term_w14:p1"},
		Projects: []team.Project{{Name: "ha", Boss: []team.Worker{
			{Pane: team.Pane{ID: "w14:p1", TabID: "w14:t1", TerminalID: "term_w14:p1"}},
		}}},
	}
	place := daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return m, nil }, herdr.Client{SocketPath: th.path}, boardStat, 42)
	return th, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
		return place(ctx, daemon.Peer{Known: true, UID: 42, PID: 101})
	}
}

func TestBoardTerminalDuringWait(t *testing.T) {
	t.Parallel()
	th, place := terminalPlacement(t)
	st := boardStore(t)
	socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, place)
	// Read the first reply directly: Workforce retries not_ready for ten seconds.
	conn, err := net.DialTimeout("unix", socket, ready)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(ready)))
	_, err = fmt.Fprintln(conn, `{"v":1,"op":"board.wait","args":{}}`)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return waiting() == 1 }, ready, time.Millisecond)
	th.setPane("w14:p1", "terminal_id", "other")
	boardPost(t, st, "ha", "old project only")
	var reply opReply
	require.NoError(t, json.NewDecoder(conn).Decode(&reply))
	assert.Empty(t, reply.Data)
	require.NotNil(t, reply.Error)
	assert.Equal(t, "not_ready", reply.Error.Code)
}

// The old filtered wait must not retry past the new boss's wait when its
// final terminal check fails. A retry would consume the quiet post (#394).
func TestBoardTerminalSupersededPage(t *testing.T) {
	t.Parallel()
	th, place := terminalPlacement(t)
	r := &wakeRig{t: t, st: boardStore(t), dir: shortDir(t)}
	var calls atomic.Int32
	placing, release := make(chan struct{}), make(chan struct{})
	r.socket, r.stop, r.waiting = daemon.ServeBoard(t, r.dir, r.st, func(ctx context.Context, peer daemon.Peer) (daemon.BoardCaller, error) {
		switch calls.Add(1) {
		case 1:
			return place(ctx, peer)
		case 2:
			close(placing)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return place(ctx, peer)
		default:
			return theBoss, nil
		}
	})
	quietPost(t, r.st)
	old := r.own(t.Context(), daemon.BoardWaitRequest{Timeout: 2 * time.Second, Skip: &[]string{"ci_passed"}})
	select {
	case <-placing:
	case <-time.After(ready):
		t.Fatal("no page recheck")
	}
	th.setPane("w14:p1", "terminal_id", "other")
	// The new wait sees the quiet post and completes before the recheck.
	_, err := boardOp[daemon.BoardStateResult](t, r.socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Second})
	require.NoError(t, err)
	close(release)
	oldErr := ended(t, old, "old wait did not end")
	state, err := r.st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.Zero(t, state.Mark)
	assert.Equal(t, "superseded", refusedWith(t, oldErr))
}
