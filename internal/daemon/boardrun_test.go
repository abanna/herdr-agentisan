package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// askLine sends one request line to the daemon's socket and returns its
// answer line.
func askLine(t *testing.T, sock, line string) string {
	t.Helper()
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	require.NoError(t, c.SetDeadline(time.Now().Add(20*time.Second)))
	_, err = c.Write([]byte(line + "\n"))
	require.NoError(t, err)
	got, err := bufio.NewReader(c).ReadString('\n')
	require.NoError(t, err)
	return got
}

// opReply is an answer line, decoded.
type opReply struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeReply(t *testing.T, line string) opReply {
	t.Helper()
	var r opReply
	require.NoError(t, json.Unmarshal([]byte(line), &r), line)
	return r
}

// boardTeam runs the real daemon, with the real placement, for team ha: the
// boss in w14:p1, ha-coder-1 in w14:p2, and a post of ha-coder-1's carrying
// body on ha's board. It returns the fake herdr, the daemon's socket, and
// place, which sets the shell each pane runs.
func boardTeam(t *testing.T, body string, extra ...map[string]any) (th *teamHerdr, sock string, place func(map[string]uint32)) {
	t.Helper()
	th = newTeamHerdr(t)
	withTeam(th)
	th.mu.Lock()
	th.panes = append(th.panes, extra...)
	th.mu.Unlock()
	th.setAgents(named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	stateDir := shortDir(t)
	seedRow(t, stateDir, th, "ha-coder-1", "w14:p2", "term_w14:p2", 0, 0)
	st := stateStore(t, stateDir, th)
	_, err := st.Post(t.Context(), store.BoardPost{Project: "ha", Channel: store.ChannelTeam, Author: store.Address{Kind: store.KindWorker, ID: "ha-coder-1"}, Kind: "post", Body: body, At: time.Now()})
	require.NoError(t, err)
	serving(t, teamOpts(t, stateDir, th, workforceConfig(t)), th.fakeHerdr)
	sock = socketPath(t, stateDir, th.path)
	place = func(shells map[string]uint32) {
		th.mu.Lock()
		defer th.mu.Unlock()
		for pane := range th.shells {
			th.shells[pane] = 1
		}
		maps.Copy(th.shells, shells)
	}
	return th, sock, place
}

// readsOnce asks board.read {all} until the team poll's model places the
// caller (not_ready until then) and returns that answer.
func readsOnce(t *testing.T, sock string) opReply {
	t.Helper()
	var r opReply
	require.Eventually(t, func() bool {
		r = decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.read","args":{"all":true}}`))
		return r.OK || (r.Error != nil && r.Error.Code != "not_ready")
	}, 30*time.Second, 100*time.Millisecond, "the poll's model places the caller")
	return r
}

// Replay herdr 0.9.5's two workspace.list answers after the original root
// closes. The dashboard above the old boss becomes the root in both cases.
func TestWorkspaceLabelAtBossShift(t *testing.T) {
	t.Parallel()
	for _, manual := range []bool{false, true} {
		t.Run(fmt.Sprintf("manual=%t", manual), func(t *testing.T) {
			t.Parallel()
			next := map[string]any{"pane_id": "w14:p3", "terminal_id": "term_w14:p3", "workspace_id": "w14", "tab_id": "w14:t1", "agent": "claude"}
			th, sock, place := boardTeam(t, "still on the board", next)
			dash := map[string]any{"pane_id": "w14:p4", "terminal_id": "term_w14:p4", "workspace_id": "w14", "tab_id": "w14:t1", "label": "ha-dashboard", "cwd": "/src/herdr-agentisan"}
			th.setPane("w14:p1", "cwd", "/src/ha")
			th.setPanes(append([]map[string]any{dash}, th.listedPanes()...))
			require.Equal(t, []string{"w14"}, haStatus(t, sock).Workspaces)

			th.setPanes(slices.DeleteFunc(th.listedPanes(), func(p map[string]any) bool { return p["pane_id"] == "w14:p1" }))
			th.setAgents(named("w14:p3", "ha-boss"), named("w14:p2", "ha-coder-1"))
			place(map[string]uint32{"w14:p3": uint32(os.Getpid())}) //nolint:gosec // G115: a pid fits
			if !manual {
				th.relabel("w14", "herdr-agentisan")
				polled(t, th.srv, 2)
				st := haStatus(t, sock)
				assert.Empty(t, st.Workspaces)
				assert.Empty(t, st.Boss)
				assert.Equal(t, 1, st.Groups[0].Occupied, "the bound worker still counts")
				assert.Equal(t, []string{lostLabel}, st.Warnings)
				for _, line := range []string{`{"v":1,"op":"board.peek","args":{}}`, `{"v":1,"op":"board.read","args":{"all":true}}`} {
					r := decodeReply(t, askLine(t, sock, line))
					require.NotNil(t, r.Error)
					assert.Equal(t, "not_allowed", r.Error.Code)
					assert.Contains(t, r.Error.Message, lostLabel)
					assert.NotContains(t, r.Error.Message, "w14")
					assert.NotContains(t, r.Error.Message, "\n")
					assert.Empty(t, r.Data)
				}
				th.relabel("w14", "ha")
			}
			polled(t, th.srv, 2)
			st := haStatus(t, sock)
			assert.Equal(t, []string{"w14"}, st.Workspaces)
			require.Len(t, st.Boss, 1)
			assert.Equal(t, "w14:p3", st.Boss[0].PaneID)
			assert.Empty(t, st.Warnings)
			r := readsOnce(t, sock)
			require.True(t, r.OK, "%+v", r.Error)
			assert.Contains(t, string(r.Data), "still on the board")
		})
	}
}

const lostLabel = "No workspace labelled ha. First find your team's workspace with herdr workspace list, then run herdr workspace rename <workspace> ha"

func TestLostLabelRequiresTheCallingBossTab(t *testing.T) {
	t.Parallel()
	th := startTeamHerdr(t, nil, nil, nil)
	withTeam(th)
	th.relabel("w14", "plugin")
	th.mu.Lock()
	th.workspaces = append(th.workspaces, herdr.WorkspaceInfo{WorkspaceID: "w2", Label: "other"})
	th.tabs = append(th.tabs, map[string]any{"workspace_id": "w2", "tab_id": "w2:t1", "label": "ot-coder-1"})
	th.panes = append(th.panes, map[string]any{"pane_id": "w2:p1", "terminal_id": "other", "workspace_id": "w2", "tab_id": "w2:t1"})
	th.mu.Unlock()
	dir := shortDir(t)
	repo := t.TempDir()
	marker := filepath.Join(repo, filepath.FromSlash(settings.BundleMarker))
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o750))
	require.NoError(t, os.WriteFile(marker, []byte("1\n"), 0o600))
	cfg := haConfig(t, quietNotices+fmt.Sprintf("\n[projects.other]\nshort = \"ot\"\nrepo = %q\n", repo))
	serving(t, teamOpts(t, dir, th, cfg), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	polled(t, th.srv, 2)
	asSender(th, "w14:p1")
	_, err := daemon.Workforce(t.Context(), sock, daemon.OpTeamStatus, nil)
	assert.Equal(t, "bad_request", refusedWith(t, err))
	assert.ErrorContains(t, err, lostLabel)
	assert.Equal(t, []string{lostLabel}, haStatus(t, sock).Warnings)
	assert.Zero(t, haStatus(t, sock).Groups[0].Occupied)
	other, err := boardOp[workforce.StatusResult](t, sock, daemon.OpTeamStatus, workforce.StatusRequest{Selector: workforce.Selector{Project: "other"}})
	require.NoError(t, err)
	assert.Equal(t, "other", other.Project)
	assert.Empty(t, other.Warnings, "a caller in ha's displaced boss tab asked for a different team")

	generic := func() {
		t.Helper()
		r := readsOnce(t, sock)
		require.NotNil(t, r.Error)
		assert.Equal(t, "not_allowed", r.Error.Code)
		assert.Contains(t, r.Error.Message, "the caller runs in no team's boss place")
		assert.NotContains(t, r.Error.Message, "workspace rename")
		req := workforce.StatusRequest{Selector: workforce.Selector{Project: "ha", CallerPane: "w14:p1"}}
		st, err := boardOp[workforce.StatusResult](t, sock, daemon.OpTeamStatus, req)
		require.NoError(t, err)
		assert.Empty(t, st.Warnings)
		_, err = daemon.Workforce(t.Context(), sock, daemon.OpTeamStatus, nil)
		assert.Equal(t, "bad_request", refusedWith(t, err))
		assert.NotContains(t, err.Error(), "workspace rename")
	}
	for _, pane := range []string{"w2:p1", "w14:p2", ""} {
		asSender(th, pane)
		generic()
	}
	asSender(th, "w14:p1")
	th.setShell("w2:p1", uint32(os.Getpid()), false) //nolint:gosec // G115: a pid fits
	generic()
	asSender(th, "w14:p1")
	th.relabel("w14", "other")
	polled(t, th.srv, 2)
	generic() // another configured team already owns this label
	th.relabel("w14", "")
	th.relabel("w2", "ha")
	polled(t, th.srv, 2)
	assert.Equal(t, []string{"w2"}, haStatus(t, sock).Workspaces)
	generic() // ha still has its label despite the lone ha-boss tab in an unnamed workspace
	th.relabel("w2", "other")
	th.relabel("w14", "plugin")
	th.mu.Lock()
	th.workspaces = append(th.workspaces, herdr.WorkspaceInfo{WorkspaceID: "w3", Label: "another"})
	th.tabs = append(th.tabs, map[string]any{"workspace_id": "w3", "tab_id": "w3:t1", "label": "ha-boss"})
	th.mu.Unlock()
	polled(t, th.srv, 2)
	generic() // two candidate tabs
}

// TestBoardOpsOnTheRealDaemon (A60, QA #133 F1): Run serves the board ops with
// the real placement, by the kernel's peer: a process in the boss's pane reads
// the board, and one in a worker's pane, or in no pane, reads nothing through
// any op, whatever fields its request forges.
func TestBoardOpsOnTheRealDaemon(t *testing.T) {
	t.Parallel()
	const marker = "BOARD-BODY-7f3a"
	pid := uint32(os.Getpid()) //nolint:gosec // G115: a pid fits
	_, sock, place := boardTeam(t, marker)

	place(map[string]uint32{"w14:p1": pid})
	r := readsOnce(t, sock)
	require.True(t, r.OK, "%+v", r.Error)

	forged := []string{
		`{"v":1,"op":"board.peek","args":{}}`,
		`{"v":1,"op":"board.read","args":{"all":true,"limit":200}}`,
		`{"v":1,"op":"board.wait","args":{"after":0,"timeout":5000000000}}`,
		`{"v":1,"op":"board.read","args":{"reader":"boss","caller_pane":"w14:p1","worker":"ha-boss","project":"ha"}}`,
		`{"v":1,"op":"board.wait","args":{"reader":"boss","caller_pane":"w14:p1"}}`,
	}
	for name, shells := range map[string]map[string]uint32{"a worker's pane": {"w14:p2": pid}, "no pane": {}} {
		place(shells)
		for _, line := range forged {
			raw := askLine(t, sock, line)
			r := decodeReply(t, raw)
			assert.False(t, r.OK, "%s: %s -> %s", name, line, raw)
			assert.NotContains(t, raw, marker, name)
			if line == forged[0] {
				require.NotNil(t, r.Error, name)
				assert.Equal(t, "not_allowed", r.Error.Code, name)
			}
		}
	}
	// No other op a worker may call carries a post.
	place(map[string]uint32{"w14:p2": pid})
	for _, line := range []string{
		`{"v":1,"op":"snapshot"}`, `{"v":1,"op":"snapshot","args":{"project":"ha"}}`, `{"v":1,"op":"health"}`,
		`{"v":1,"op":"team.status","args":{"project":"ha"}}`, `{"v":1,"op":"notices.list"}`,
	} {
		assert.NotContains(t, askLine(t, sock, line), marker, line)
	}

	place(map[string]uint32{"w14:p1": pid})
	r = decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.peek","args":{}}`))
	require.True(t, r.OK, "%+v", r.Error)
	assert.Contains(t, string(r.Data), marker)
	assert.Contains(t, string(r.Data), `"reader":"boss"`)
	assert.Contains(t, string(r.Data), `"project":"ha"`)
	var page daemon.BoardReadResult
	require.NoError(t, json.Unmarshal(r.Data, &page))
	r = decodeReply(t, askLine(t, sock, fmt.Sprintf(`{"v":1,"op":"board.seen","args":{"upto":%d,"boss_project":"ha"}}`, page.Newest)))
	require.True(t, r.OK, "%+v", r.Error)
	r = decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.wait","args":{"timeout":5000000000}}`))
	require.True(t, r.OK, "%+v", r.Error)
	assert.Contains(t, string(r.Data), `"timed_out":true`, "every post is marked, so the wait times out")
}

// TestBoardFeedBesideTheBoss (#365, A60) exercises the real tabs resolver.
// The feed shares the boss's mark only while no pane here holds the name.
func TestBoardFeedBesideTheBoss(t *testing.T) {
	t.Parallel()
	pid := uint32(os.Getpid()) //nolint:gosec // G115: a pid fits
	feed := map[string]any{"pane_id": "w14:p1G", "terminal_id": "term_w14:p1G", "workspace_id": "w14", "tab_id": "w14:t1", "agent": nil}
	th, sock, place := boardTeam(t, "a post", feed)
	place(map[string]uint32{"w14:p1G": pid})
	refused := readsOnce(t, sock)
	require.NotNil(t, refused.Error)
	assert.Equal(t, "not_allowed", refused.Error.Code)
	assert.Contains(t, refused.Error.Message, "w14:p1")
	th.setAgents(named("w14:p2", "ha-coder-1"))
	r := readsOnce(t, sock)
	require.True(t, r.OK, "%+v", r.Error)
	assert.Contains(t, string(r.Data), `"reader":"boss"`)
	assert.Contains(t, string(r.Data), `"project":"ha"`)
}

// TestBoardPeerHelper is no test: TestBoardPlacesTheConnectingProcess runs
// the test binary as a child that prints its pid, waits for a line on stdin,
// then asks board.read {all}, which moves no mark, on BOARD_PEER_SOCKET and
// prints the answer.
func TestBoardPeerHelper(t *testing.T) {
	sock := os.Getenv("BOARD_PEER_SOCKET")
	if sock == "" {
		return
	}
	fmt.Println(os.Getpid())
	in := bufio.NewReader(os.Stdin)
	if _, err := in.ReadString('\n'); err != nil {
		os.Exit(2)
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		os.Exit(2)
	}
	if _, err := c.Write([]byte(`{"v":1,"op":"board.read","args":{"all":true}}` + "\n")); err != nil {
		os.Exit(2)
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	fmt.Print(line)
	os.Exit(0)
}

// TestBoardPlacesTheConnectingProcess (A60, QA #133 A17): the caller is the
// process that connected, a child of the test, never the daemon's own
// process: the child reads only when it, or the test it descends from, runs
// in the boss's pane, and never from a worker's.
func TestBoardPlacesTheConnectingProcess(t *testing.T) {
	t.Parallel()
	const marker = "CHILD-PEER-7f3a"
	_, sock, place := boardTeam(t, marker)
	self := uint32(os.Getpid()) //nolint:gosec // G115: a pid fits
	place(map[string]uint32{"w14:p1": self})
	require.True(t, readsOnce(t, sock).OK, "the poll's model places the boss")

	child := func(t *testing.T) (uint32, func() string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestBoardPeerHelper$") //nolint:gosec // G204: the test binary itself
		cmd.Env = append(os.Environ(), "BOARD_PEER_SOCKET="+sock)
		in, err := cmd.StdinPipe()
		require.NoError(t, err)
		out, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		r := bufio.NewReader(out)
		line, err := r.ReadString('\n')
		require.NoError(t, err)
		pid, err := strconv.ParseUint(strings.TrimSpace(line), 10, 32)
		require.NoError(t, err)
		return uint32(pid), func() string {
			_, err := in.Write([]byte("go\n"))
			require.NoError(t, err)
			answer, err := r.ReadString('\n')
			require.NoError(t, err)
			return answer
		}
	}
	tests := []struct {
		name  string
		where func(child uint32) map[string]uint32
		reads bool
	}{
		{"the child is the boss pane's shell", func(c uint32) map[string]uint32 { return map[string]uint32{"w14:p1": c} }, true},
		{"the child is a worker pane's shell", func(c uint32) map[string]uint32 { return map[string]uint32{"w14:p2": c} }, false},
		{"the child descends from the boss pane's shell", func(uint32) map[string]uint32 { return map[string]uint32{"w14:p1": self} }, true},
		{"the child descends from a worker pane's shell", func(uint32) map[string]uint32 { return map[string]uint32{"w14:p2": self} }, false},
	}
	for _, tc := range tests {
		pid, ask := child(t)
		place(tc.where(pid))
		raw := ask()
		r := decodeReply(t, raw)
		if tc.reads {
			assert.True(t, r.OK, "%s: %s", tc.name, raw)
			assert.Contains(t, raw, marker, tc.name)
			continue
		}
		assert.False(t, r.OK, "%s: %s", tc.name, raw)
		assert.NotContains(t, raw, marker, tc.name)
		assert.Contains(t, raw, "not_allowed", tc.name)
	}
}

func TestFilteredWaitLostReplyLeavesHitUnread(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, stop, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	body := strings.Repeat("<", store.MaxBody)
	for range 40 {
		boardPost(t, st, "ha", body)
	}
	c, err := net.DialTimeout("unix", socket, time.Second)
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	require.NoError(t, c.SetDeadline(time.Now().Add(8*time.Second)))
	_, err = fmt.Fprintln(c, `{"v":1,"op":"board.wait","args":{"skip":["approved"]}}`)
	require.NoError(t, err)
	var first [1]byte
	_, err = c.Read(first[:])
	require.NoError(t, err)
	start := time.Now()
	stop()
	assert.Less(t, time.Since(start), 7*time.Second)
	state, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.Equal(t, 40, state.Unread)
}

func TestFilteredWaitRechecksPlacement(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	var calls int
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		calls++
		if calls == 1 {
			return theBoss, nil
		}
		return theUser, nil
	})
	boardPost(t, st, "ha", "boss only")
	_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, skipWait(time.Second))
	assert.Equal(t, "not_allowed", refusedWith(t, err))
}

func TestFilteredWaitEscapedPageFitsReply(t *testing.T) {
	t.Parallel()
	st := boardStore(t)
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, as(theBoss))
	body := strings.Repeat("<", store.MaxBody)
	for range store.MaxBoardRead {
		boardPost(t, st, "ha", body)
	}
	next := boardPost(t, st, "ha", "later")
	got, err := boardOp[filteredPage](t, socket, daemon.OpBoardWait, skipWait(5*time.Second))
	require.NoError(t, err)
	require.Len(t, got.Posts, store.MaxBoardRead)
	assert.Equal(t, body, got.Posts[store.MaxBoardRead-1].Body)
	require.NotNil(t, got.More)
	assert.Equal(t, 1, *got.More)
	assert.Equal(t, next.Seq-1, got.Through)
}
