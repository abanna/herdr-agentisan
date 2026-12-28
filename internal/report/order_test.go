package report_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// One terminal, even when its id changes. As in herdr's metadata_tokens.rs,
// a missing seq writes without advancing the source and a tie returns OK.
type orderPane struct {
	report.Pane
	client herdr.Client
	mu     sync.Mutex
	tokens map[string]string
	seq    uint64
	writes []stageParams
}

func startOrderPane(t *testing.T, pause func(string)) *orderPane {
	t.Helper()
	p := &orderPane{tokens: map[string]string{"item": "A", "stage": "before", "stage_at": "10", "ctx": "33"}}
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		if pause != nil {
			pause(r.Method)
		}
		if r.Method == list {
			return itemHerdr(p.snapshot()["item"])(r)
		}
		var m stageParams
		if assert.Equal(t, reportM, r.Method) && assert.NoError(t, json.Unmarshal(r.Params, &m)) {
			p.apply(m)
		}
		if pause != nil {
			pause("reply")
		}
		return okReply(r)
	})
	p.Pane = report.Pane{SocketPath: srv.Path, PaneID: "w14:p1", Now: reportedAt}
	p.client = herdr.Client{SocketPath: srv.Path}
	return p
}

func (p *orderPane) apply(m stageParams) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writes = append(p.writes, m)
	if m.Seq != 0 {
		if m.Seq <= p.seq {
			return
		}
		p.seq = m.Seq
	}
	maps.Copy(p.tokens, m.Tokens)
}

func (p *orderPane) snapshot() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.tokens)
}

func (p *orderPane) check(t *testing.T, item, stage string) {
	t.Helper()
	got := p.snapshot()
	assert.Equal(t, item, got["item"])
	assert.Equal(t, stage, got["stage"])
	assert.Equal(t, "33", got["ctx"])
	assert.Equal(t, report.FormatStageAt(reportedAt()), got["item_at"])
	if stage == "" {
		assert.Empty(t, got["stage_at"])
	} else {
		assert.Equal(t, report.FormatStageAt(reportedAt()), got["stage_at"])
	}
}

// Pause one request only. Later calls, including another pane, can proceed.
func pauseAt(t *testing.T, where string) (func(string), <-chan struct{}, func()) {
	t.Helper()
	paused, release := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	resume := sync.OnceFunc(func() { close(release) })
	return func(at string) {
		if at == where && held.CompareAndSwap(false, true) {
			close(paused)
			select {
			case <-release:
			case <-t.Context().Done():
			}
		}
	}, paused, resume
}

func asyncReport(ctx context.Context, p report.Pane, client report.Reporter, payload string) <-chan error {
	done := make(chan error, 1)
	go func() {
		var err error
		if payload == "" {
			_, err = report.Stage(ctx, client, p, "B", "new")
		} else {
			_, err = report.Turn(ctx, client, p, strings.NewReader(payload))
		}
		done <- err
	}()
	return done
}

// Off Linux the queue's lock belongs to the process (lock_other.go). It orders
// hooks and steps, which are processes, but not two reports of one process. So
// here a report that another must wait for runs in its own process, and a test
// that cannot do that runs only where the lock belongs to the open file.
func needsOpenFileLock(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("one process's reports share one lock here")
	}
}

// ownProcess starts a report in a process of its own, a Stage when payload is
// empty. A Turn has reached stdin, so has its place, once this returns, and
// reads EOF only on release. Cancelling ctx kills the process.
func (p *orderPane) ownProcess(t *testing.T, ctx context.Context, payload string) (func(), <-chan error) {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTurnOrderWriterExit$")
	cmd.Env = []string{"ORDER_TEST_SOCKET=" + p.SocketPath, "ORDER_TEST_PANE=" + p.PaneID}
	if payload == "" {
		cmd.Env = append(cmd.Env, "ORDER_TEST_STAGE=1")
	}
	out := &childOutput{started: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = out, out
	w, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() {
		if err := cmd.Wait(); err != nil {
			done <- fmt.Errorf("%w: %s", err, out.text.String())
			return
		}
		done <- nil
	}()
	release := sync.OnceFunc(func() { _ = w.Close() })
	t.Cleanup(release)
	if payload != "" {
		waitPause(t, out.started)
		_, err = io.WriteString(w, payload)
		require.NoError(t, err)
	}
	return release, done
}

// childOutput keeps what the process prints. Its first output says that the
// report is reading stdin, or that it failed before.
type childOutput struct {
	text    bytes.Buffer
	once    sync.Once
	started chan struct{}
}

func (o *childOutput) Write(b []byte) (int, error) {
	defer o.once.Do(func() { close(o.started) })
	return o.text.Write(b)
}

type announceRead struct {
	io.Reader
	once sync.Once
}

func (r *announceRead) Read(buf []byte) (int, error) {
	r.once.Do(func() { fmt.Println("reading") })
	return r.Reader.Read(buf)
}

// reportAsChild is ownProcess's other side. It reports false in the test itself.
func reportAsChild(t *testing.T) bool {
	t.Helper()
	sock := os.Getenv("ORDER_TEST_SOCKET")
	if sock == "" {
		return false
	}
	p := report.Pane{SocketPath: sock, PaneID: os.Getenv("ORDER_TEST_PANE"), Now: reportedAt}
	client := herdr.Client{SocketPath: sock}
	var err error
	if os.Getenv("ORDER_TEST_STAGE") != "" {
		_, err = report.Stage(t.Context(), client, p, "B", "new")
	} else {
		_, err = report.Turn(t.Context(), client, p, &announceRead{Reader: os.Stdin})
	}
	require.NoError(t, err)
	return true
}

func waitPause(t *testing.T, paused <-chan struct{}) {
	t.Helper()
	select {
	case <-paused:
	case <-time.After(3 * time.Second):
		t.Fatal("report never reached pause")
	}
}

// The old write has been sent, including any decision made from pane.list.
// Give the competing report a chance to overtake it, then allow both to finish.
func TestTurnOrder(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ first, second, item, stage string }{
		"older item":       {claudeStop("item: B"), claudePrompt("item: C"), "C", ""},
		"older stage":      {claudeStop("BOSS: old"), claudePrompt("item: B"), "B", ""},
		"older clear":      {claudePrompt("item: B"), claudeStop("BOSS: new"), "B", "new"},
		"pipeline":         {claudePrompt("item: B"), "", "B", "new"},
		"pipeline first":   {"", claudePrompt("item: C"), "C", ""},
		"renewal":          {claudeStop("item: B\nBOSS: new"), claudePrompt("item: B"), "B", "new"},
		"stage then stage": {claudeStop("item: B\nBOSS: old"), claudeStop("BOSS: new"), "B", "new"},
		"unlisted alias":   {claudeStop("item: B\nBOSS: old"), claudeStop("item: C\nBOSS: new"), "C", "new"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pause, paused, resume := pauseAt(t, reportM)
			p := startOrderPane(t, pause)
			defer resume()
			if name == "unlisted alias" {
				p.PaneID = "alias"
			}
			release, first := p.ownProcess(t, t.Context(), tc.first)
			release()
			waitPause(t, paused)
			timer := time.AfterFunc(150*time.Millisecond, resume)
			defer timer.Stop()
			err := <-asyncReport(t.Context(), p.Pane, p.client, tc.second)
			resume()
			require.NoError(t, err)
			require.NoError(t, <-first)
			p.check(t, tc.item, tc.stage)
		})
	}
}

// Returning from Write proves the hook reached stdin. Hold back EOF.
func (p *orderPane) atInput(t *testing.T, ctx context.Context, payload string) (func(), <-chan error) {
	t.Helper()
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := report.Turn(ctx, p.client, p.Pane, r)
		_ = r.Close()
		done <- err
	}()
	release := sync.OnceFunc(func() { _ = w.Close() })
	t.Cleanup(release)
	_, err := io.WriteString(w, payload)
	require.NoError(t, err)
	return release, done
}

// Reach stdin in a known order, finish reading in reverse. The item changes
// twice even though the last item looks like the original one.
func TestTurnOrderTriples(t *testing.T) {
	t.Parallel()
	for name, pair := range map[string][2]string{
		"delayed transition": {claudePrompt("item: B"), claudeStop("BOSS: forB")},
		"stale pair":         {claudeStop("item: A\nBOSS: stale"), claudePrompt("item: B")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := startOrderPane(t, nil)
			releaseA, first := p.ownProcess(t, t.Context(), pair[0])
			releaseB, second := p.ownProcess(t, t.Context(), pair[1])
			releaseC, last := p.atInput(t, t.Context(), claudePrompt("item: A"))
			releaseC()
			defer time.AfterFunc(80*time.Millisecond, releaseB).Stop()
			defer time.AfterFunc(160*time.Millisecond, releaseA).Stop()
			require.NoError(t, <-last)
			require.NoError(t, <-second)
			require.NoError(t, <-first)
			p.check(t, "A", "")
		})
	}
}

// A cancelled middle writer must not let the tail jump the first slot.
func TestTurnOrderCancelledMiddle(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	releaseA, first := p.ownProcess(t, t.Context(), claudeStop("item: A\nBOSS: old"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	releaseB, middle := p.atInput(t, ctx, claudeStop("item: B\nBOSS: mid"))
	releaseC, last := p.atInput(t, t.Context(), claudePrompt("item: C"))
	cancel()
	releaseB()
	require.ErrorIs(t, <-middle, context.Canceled)
	releaseC()
	defer time.AfterFunc(100*time.Millisecond, releaseA).Stop()
	require.NoError(t, <-last)
	require.NoError(t, <-first)
	p.check(t, "C", "")
	assert.Len(t, p.writes, 2)
}

func TestTurnOrderNoFallback(t *testing.T) {
	t.Parallel()
	for _, point := range []string{list, reportM, "reply"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			pause, paused, resume := pauseAt(t, point)
			p := startOrderPane(t, pause)
			defer resume()
			initial := claudeStop("item: B\nBOSS: mid")
			if point == list {
				initial = claudePrompt("item: B")
			}
			release, first := p.ownProcess(t, t.Context(), initial)
			release()
			waitPause(t, paused)
			before := p.snapshot()
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			assert.ErrorIs(t, <-asyncReport(ctx, p.Pane, p.client, claudePrompt("item: C")), context.DeadlineExceeded)
			assert.Equal(t, before, p.snapshot())
			resume()
			require.NoError(t, <-first)
			require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, claudePrompt("item: D")))
			p.check(t, "D", "")
			p.mu.Lock()
			defer p.mu.Unlock()
			assert.Len(t, p.writes, 2)
		})
	}
}

// The server can finish an already submitted write after the writer dies.
// No lock alone can keep it from replacing the next successful report.
func TestTurnOrderWriterExit(t *testing.T) {
	if reportAsChild(t) {
		return
	}
	t.Parallel()
	for _, point := range []string{reportM, "reply"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			pause, paused, resume := pauseAt(t, point)
			finished := make(chan struct{}, 1)
			p := startOrderPane(t, func(at string) {
				pause(at)
				if at == "reply" {
					select {
					case finished <- struct{}{}:
					default:
					}
				}
			})
			defer resume()
			writer, kill := context.WithCancel(t.Context())
			defer kill()
			release, killed := p.ownProcess(t, writer, claudeStop("item: B\nBOSS: old"))
			release()
			waitPause(t, paused)
			other := p.Pane
			other.PaneID = "w14:p2"
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			require.NoError(t, <-asyncReport(ctx, other, p.client, claudeStop("item: other")))
			<-finished
			assert.ErrorIs(t, <-asyncReport(ctx, p.Pane, p.client, claudePrompt("item: C")), context.DeadlineExceeded)
			select {
			case <-finished:
			default:
			}
			kill()
			require.Error(t, <-killed)
			require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, claudeStop("item: C\nBOSS: new")))
			<-finished
			resume()
			waitPause(t, finished)
			p.check(t, "C", "new")
		})
	}
}

// The inherited id is stable even if a move changes the id returned to a
// later lookup. Hold the old answer until the next caller has started.
type movedPane struct {
	herdr.Client
	pause func(string)
	reads atomic.Int32
}

func (m *movedPane) PaneProcessInfo(_ context.Context, _ string) (herdr.ProcessInfo, error) {
	id := "w14:p1"
	if m.reads.Add(1) == 1 {
		id = "previous"
		m.pause("move")
	}
	return herdr.ProcessInfo{PaneID: id, ShellPID: 600}, nil
}

func TestTurnOrderMove(t *testing.T) {
	needsOpenFileLock(t)
	t.Parallel()
	p := startOrderPane(t, nil)
	p.Lineage = report.ReadLineage(5000, newProcTable(oursProcs()).stat).WithCmdline(argv(claudeArgv))
	pause, paused, resume := pauseAt(t, "move")
	defer resume()
	m := &movedPane{Client: p.client, pause: pause}
	first := asyncReport(t.Context(), p.Pane, m, claudeStop("item: B\nBOSS: old"))
	waitPause(t, paused)
	timer := time.AfterFunc(150*time.Millisecond, resume)
	defer timer.Stop()
	err := <-asyncReport(t.Context(), p.Pane, m, claudeStop("item: C\nBOSS: new"))
	resume()
	require.NoError(t, err)
	require.NoError(t, <-first)
	p.check(t, "C", "new")
}

func TestTurnOrderWallAndLegacy(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	wall := time.Now().UnixNano()
	require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, ""))
	before := p.snapshot()
	p.Now = func() time.Time { return time.Unix(100, 0) }
	require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, claudePrompt("item: B")))
	p.mu.Lock()
	writes := p.writes
	p.mu.Unlock()
	require.Len(t, writes, 2)
	stage, renew := writes[0], writes[1]
	assert.Positive(t, stage.Seq)
	assert.Greater(t, renew.Seq, stage.Seq)
	assert.Less(t, stage.Seq, uint64(wall), "seq must use the monotonic clock")
	assert.Equal(t, stage.Source, renew.Source)
	assert.Equal(t, uint64(86400000), renew.TTLMs)
	assert.Equal(t, map[string]string{"item": "B", "item_at": "100"}, renew.Tokens)
	assert.Equal(t, before["stage_at"], p.snapshot()["stage_at"])
	// Equal and older packets are acknowledged but ignored. An old binary
	// can still write unsequenced. The next ordered write must recover.
	p.apply(stageParams{Seq: renew.Seq, Tokens: map[string]string{"item": "ignored"}})
	assert.Equal(t, "B", p.snapshot()["item"])
	p.apply(stageParams{Tokens: map[string]string{"item": "legacy"}})
	p.apply(stage)
	assert.Equal(t, "legacy", p.snapshot()["item"])
	require.NoError(t, <-asyncReport(t.Context(), p.Pane, p.client, claudePrompt("item: B")))
	assert.Empty(t, p.snapshot()["stage"])
}

func TestTurnOrderUnavailable(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	p.SocketPath = t.TempDir() + "/absent/socket"
	input := strings.NewReader(claudeStop("BOSS: failed"))
	_, err := report.Turn(t.Context(), p.client, p.Pane, input)
	assert.Error(t, err)
	assert.Zero(t, input.Len(), "still drain the hook")
	assert.Error(t, <-asyncReport(t.Context(), p.Pane, p.client, ""))
	p.mu.Lock()
	defer p.mu.Unlock()
	assert.Empty(t, p.writes)
}

func checkOrderedPatch(t *testing.T, want, got string) {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(got), &fields))
	var seq uint64
	require.NoError(t, json.Unmarshal(fields["seq"], &seq))
	assert.Positive(t, seq)
	delete(fields, "seq")
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(raw))
}

type cancelReader struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelReader) Read(buf []byte) (int, error) {
	r.cancel()
	return r.Reader.Read(buf)
}

func TestTurnOrderExpiredDuringInput(t *testing.T) {
	t.Parallel()
	p := report.Pane{SocketPath: t.TempDir() + "/sock", PaneID: "p"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rep := &deadlineReporter{}
	_, err := report.Turn(ctx, rep, p, cancelReader{strings.NewReader(claudeStop("BOSS: cancelled")), cancel})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, rep.deadlines)
}

func TestTurnOrderSlotPaths(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"sock", "-option", "日 本", "e\u0301", "\xff", "../not-a-path-as-pane-id"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := startOrderPane(t, nil)
			p.SocketPath = t.TempDir() + "/sock"
			p.PaneID = name
			slot := fmt.Sprintf("%s.%x", p.SocketPath, sha256.Sum256([]byte(name)))
			target := t.TempDir() + "/missing"
			require.NoError(t, os.Symlink(target, slot))
			assert.Error(t, <-asyncReport(t.Context(), p.Pane, p.client, ""))
			assert.NoFileExists(t, target)
			p.mu.Lock()
			defer p.mu.Unlock()
			assert.Empty(t, p.writes)
		})
	}
}

func TestTurnOrderSlowInput(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	release, hung := p.ownProcess(t, t.Context(), claudeStop("nothing stated"))
	defer release()
	prompted, prompt := p.ownProcess(t, t.Context(), claudePrompt("item: B"))
	prompted()
	time.Sleep(time.Second)
	stop := asyncReport(t.Context(), p.Pane, p.client, claudeStop("BOSS: forB"))
	time.Sleep(4300 * time.Millisecond)
	release()
	assert.Error(t, <-hung)
	assert.NoError(t, <-prompt)
	assert.NoError(t, <-stop)
	p.check(t, "B", "forB")
}

// Agentisan gives a pipeline step two seconds.
func TestTurnOrderPipelineBehindSlowInput(t *testing.T) {
	t.Parallel()
	p := startOrderPane(t, nil)
	release, hung := p.ownProcess(t, t.Context(), claudeStop("item: stale"))
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	assert.NoError(t, <-asyncReport(ctx, p.Pane, p.client, ""))
	release()
	assert.Error(t, <-hung)
	p.check(t, "B", "new")
}

// Hooks that enter together must all get a place at once.
func TestTurnOrderGate(t *testing.T) {
	needsOpenFileLock(t)
	t.Parallel()
	for round := range 12 {
		p := startOrderPane(t, nil)
		at, done := make(chan struct{}, 5), make(chan error, 5)
		var ws []*io.PipeWriter
		for range 5 {
			r, w := io.Pipe()
			ws = append(ws, w)
			t.Cleanup(func() { _ = w.Close() })
			go func() { _, err := report.Turn(t.Context(), p.client, p.Pane, r); done <- err }()
			go func() { _, _ = io.WriteString(w, claudeStop("item: B")); at <- struct{}{} }()
		}
		for range 5 {
			select {
			case <-at:
			case <-time.After(time.Second):
				t.Fatalf("round %d: a hook has no place while others hold theirs", round)
			}
		}
		for _, w := range ws {
			_ = w.Close()
		}
		for range 5 {
			require.NoError(t, <-done)
		}
	}
}
