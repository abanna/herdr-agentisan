package daemon_test

import (
	"context"
	"encoding/json"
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

// The same pane and process move to another project's boss place while a
// wait is on. A fresh peek sees the new board, so the wait must not answer for
// the old one (#359), whether a post wakes it or it times out. The refusal
// moves no mark, so the next wait finds the new post.
func TestBoardWaitRefusesAMovedCaller(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		filtered bool
		postOld  bool
	}{
		{"plain timeout", false, false},
		{"plain old board wakes", false, true},
		{"filtered empty timeout", true, false},
		{"filtered nonempty rechecks", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := boardStore(t)
			var model atomic.Pointer[team.Model]
			move := func(project string) {
				model.Store(&team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{
					Name: project,
					Boss: []team.Worker{{Pane: team.Pane{ID: theBoss.Pane, TabID: "t1"}}},
				}}})
			}
			move(theBoss.Project)
			view := func() (*team.Model, map[string]string) { return model.Load(), nil }
			place := daemon.PlaceBoardCaller(view, placeHerdr(t, false), boardStat, 42)
			socket, _, waiting := daemon.ServeBoard(t, shortDir(t), st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
				return place(ctx, daemon.Peer{Known: true, UID: 42, PID: 101})
			})

			req := daemon.BoardWaitRequest{Timeout: 2 * time.Second}
			if tc.filtered {
				req.Skip = &[]string{"ci_passed"}
			}
			type answer struct {
				data []byte
				err  error
			}
			done := make(chan answer, 1)
			start := time.Now()
			go func() {
				data, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, req)
				done <- answer{data, err}
			}()
			require.Eventually(t, func() bool { return waiting() == 1 }, req.Timeout, time.Millisecond)
			move("assay")
			post := boardPost(t, st, "assay", "review needed")
			require.Less(t, time.Since(start), req.Timeout, "new post must precede the deadline")
			peek, err := boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
			require.NoError(t, err)
			require.Equal(t, "assay", peek.Project)
			require.Len(t, peek.Posts, 1)
			require.Equal(t, post.ID, peek.Posts[0].ID)
			if tc.postOld {
				boardPost(t, st, theBoss.Project, "old project only")
			}
			got := <-done
			if got.err == nil {
				var state daemon.BoardStateResult
				require.NoError(t, json.Unmarshal(got.data, &state))
				t.Fatalf("peek sees %s seq %d, but wait answered %+v instead of refusing the move", peek.Project, post.Seq, state)
			}
			require.Equal(t, "not_allowed", refusedWith(t, got.err))
			for _, project := range []string{theBoss.Project, "assay"} {
				state, err := st.BoardStatus(t.Context(), project, store.ReaderBoss)
				require.NoError(t, err)
				assert.Zero(t, state.Mark, "%s's mark", project)
			}
			next, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: time.Second})
			require.NoError(t, err)
			assert.Equal(t, "assay", next.Project)
			assert.Equal(t, 1, next.Unread)
		})
	}
}

// What comes while a plain wait's caller is placed again: a later wait and the
// daemon's stop end it, and so does finding the caller in no boss's place. A
// probe that fails says nothing of a move, so the wait answers (#365).
func TestPlainWaitEndsWhilePlacedAgain(t *testing.T) {
	t.Parallel()
	for end, code := range map[string]string{
		"a later wait": "superseded", "the daemon stops": "daemon_gone",
		"it is placed nowhere": "not_allowed", "a probe fails": "",
		"it is on another pane": "not_allowed", "it is another reader": "not_allowed",
	} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			st := boardStore(t)
			boardPost(t, st, theBoss.Project, "there already")
			var calls atomic.Int32
			placing, release := make(chan struct{}), make(chan struct{})
			socket, stop, _ := daemon.ServeBoard(t, shortDir(t), st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
				if calls.Add(1) != 2 { // the second is the first wait placed again
					return theBoss, nil
				}
				close(placing)
				select {
				case <-release:
				case <-ctx.Done():
				}
				who := theBoss
				switch end {
				case "it is on another pane":
					who.Pane = "w1:pS"
				case "it is another reader":
					who.Reader = store.ReaderUser
				case "it is placed nowhere":
					return daemon.BoardCaller{}, daemon.ErrNotAllowed
				case "a probe fails":
					return daemon.BoardCaller{}, daemon.ErrCannotPlace
				}
				return who, nil
			})
			done := make(chan error, 1)
			go func() {
				_, err := daemon.Workforce(t.Context(), socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: 5 * time.Second})
				done <- err
			}()
			select {
			case <-placing:
			case err := <-done:
				t.Fatalf("the wait answered without being placed again: %v", err)
			}
			switch end {
			case "a later wait":
				_, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{})
				require.NoError(t, err)
				close(release)
			case "the daemon stops":
				go stop()
			default:
				close(release)
			}
			if code == "" {
				require.NoError(t, <-done)
				return
			}
			err := <-done
			assert.Equal(t, code, refusedWith(t, err))
			if code == "not_allowed" {
				assert.ErrorContains(t, err, "place changed")
			}
		})
	}
}

// A hook's timed out ask is not placed again: its next ask is, and a refusal
// of this one would end the hook for good.
func TestAHooksTimeoutIsNotPlacedAgain(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	socket, _, _ := daemon.ServeBoard(t, shortDir(t), boardStore(t), func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		if calls.Add(1) != 1 {
			return daemon.BoardCaller{}, daemon.ErrNotAllowed
		}
		return theBoss, nil
	})
	got, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Wake: "s1", Timeout: time.Second})
	require.NoError(t, err)
	assert.True(t, got.TimedOut)
}

// A shift change while the old pane's wait is placed again, on each way out of
// a wait: once the new pane waits too, the old wait is superseded, though its
// pane has lost the name or moved to another project. Until then the old wait
// gets the original refusal. Neither exit marks the page read.
func TestAShiftChangeEndsTheOldWait(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		req   daemon.BoardWaitRequest
		post  bool
		moved bool
	}{
		"a post":                       {daemon.BoardWaitRequest{Timeout: time.Minute}, true, false},
		"a timeout":                    {daemon.BoardWaitRequest{Timeout: 200 * time.Millisecond}, false, false},
		"a filtered page":              {daemon.BoardWaitRequest{Timeout: time.Minute, Skip: &[]string{"ci_passed"}}, true, false},
		"a filtered page after a move": {daemon.BoardWaitRequest{Timeout: time.Minute, Skip: &[]string{"ci_passed"}}, true, true},
		"a filtered timeout":           {daemon.BoardWaitRequest{Timeout: 200 * time.Millisecond, Skip: &[]string{"ci_passed"}}, false, false},
	} {
		for _, replaced := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", the new pane waits", false: ", the new pane has yet to wait"}[replaced], func(t *testing.T) {
				t.Parallel()
				const oldPane, newPane = 101, 501
				h, place := besideTeam(t, team.Worker{Pane: team.Pane{Agent: "claude"}})
				h.holder.Store(&herdr.Agent{PaneID: "w1:pB", Name: "ha-boss"})
				r := &wakeRig{t: t, st: boardStore(t), dir: shortDir(t)}
				var calls atomic.Int32
				placing, release := make(chan struct{}), make(chan struct{})
				r.socket, r.stop, r.waiting = daemon.ServeBoard(t, r.dir, r.st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
					switch calls.Add(1) {
					case 1:
						return place(oldPane)
					case 2: // the old wait placed again
						close(placing)
						select {
						case <-release:
						case <-ctx.Done():
						}
						if tc.moved {
							moved := theBoss
							moved.Project = "assay"
							return moved, nil
						}
						return place(oldPane)
					default:
						return place(newPane)
					}
				})
				page := tc.post && tc.req.Skip != nil
				if page {
					quietPost(t, r.st)
					boardPost(t, r.st, "ha", "review needed")
				}
				old := r.own(t.Context(), tc.req)
				if tc.post && !page {
					r.inForce(1)
					boardPost(t, r.st, "ha", "review needed")
				}
				select {
				case <-placing:
				case err := <-old:
					t.Fatalf("the wait ended without being placed again: %v", err)
				}
				h.holder.Store(&herdr.Agent{PaneID: "w1:pE", Name: "ha-boss"})
				if replaced {
					_, err := boardOp[daemon.BoardStateResult](t, r.socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Timeout: 10 * time.Millisecond})
					require.NoError(t, err)
				}
				close(release)
				err := ended(t, old, "the old wait goes on")
				if replaced {
					assert.Equal(t, "superseded", refusedWith(t, err))
				} else {
					assert.Equal(t, "not_allowed", refusedWith(t, err))
					switch {
					case tc.moved:
						assert.EqualError(t, err, "daemon: not_allowed: "+daemon.ErrNotAllowed.Error())
					case page:
						_, refusal := place(oldPane)
						require.ErrorIs(t, refusal, daemon.ErrNotAllowed)
						assert.EqualError(t, err, "daemon: not_allowed: "+refusal.Error())
					default:
						assert.ErrorContains(t, err, "w1:pE")
					}
				}
				if page {
					t.Run("both posts stay unread", func(t *testing.T) {
						state, err := r.st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
						require.NoError(t, err)
						assert.Zero(t, state.Mark)
						assert.Equal(t, 2, state.Unread)
					})
					return
				}
				if !tc.post {
					boardPost(t, r.st, "ha", "review needed")
				}
				if replaced && tc.post {
					return // the new pane's own wait told it already
				}
				told, err := boardOp[daemon.BoardStateResult](t, r.socket, daemon.OpBoardWait, daemon.BoardWaitRequest{Wake: "new", After: new(int64), Timeout: time.Second})
				require.NoError(t, err)
				assert.False(t, told.TimedOut)
				assert.Equal(t, 1, told.Unread)
			})
		}
	}
}

// herdr hangs while a wait that timed out is placed again: the wait still
// answers inside its op's budget, as when a probe fails (#365), and never says
// the daemon stopped. A slow page check before it uses up some of that time.
func TestAHungHerdrDoesNotEndATimedOutWait(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		req  any
		slow time.Duration // how long the page check takes
	}{
		"plain":                      {req: daemon.BoardWaitRequest{Timeout: 200 * time.Millisecond}},
		"filtered":                   {req: skipWait(200 * time.Millisecond)},
		"filtered, after a slow one": {req: skipWait(200 * time.Millisecond), slow: 3 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := boardStore(t)
			hangs := int32(2)
			if tc.slow > 0 {
				quietPost(t, st)
				hangs = 3
			}
			var calls atomic.Int32
			socket, _, _ := daemon.ServeBoard(t, shortDir(t), st, func(ctx context.Context, _ daemon.Peer) (daemon.BoardCaller, error) {
				switch n := calls.Add(1); {
				case n == hangs:
					<-ctx.Done()
					return daemon.BoardCaller{}, daemon.ErrCannotPlace
				case n == 2:
					time.Sleep(tc.slow)
				}
				return theBoss, nil
			})
			got, err := boardOp[daemon.BoardStateResult](t, socket, daemon.OpBoardWait, tc.req)
			require.NoError(t, err)
			assert.True(t, got.TimedOut)
			assert.Zero(t, got.Mark)
			assert.Equal(t, hangs, calls.Load(), "placed again")
			_, err = boardOp[daemon.BoardReadResult](t, socket, daemon.OpBoardPeek, daemon.BoardPeekRequest{})
			require.NoError(t, err)
		})
	}
}
