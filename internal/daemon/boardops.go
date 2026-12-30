package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// The board ops (ADR-001 A60). The boss reads its team's board and waits
// for a post on it; the user's dashboard reads it, and says what it showed.
// A worker never reads it: each op places its caller by the kernel's peer
// credentials (Peer), never by what its request says, and refuses any
// caller that is not a team's boss or the dashboard in its boss's place or
// tab. That is policy, not a boundary: workers run as the same user (A60).
const (
	OpBoardPeek = "board.peek"
	OpBoardRead = "board.read"
	OpBoardSeen = "board.seen"
	OpBoardWait = "board.wait"
)

const (
	// BoardBudget bounds a read: the caller's placement, at most
	// a pane.get, a pane.list and a pane.process_info a pane in a boss's tab, and one
	// name check for a split (with a fallback list), then one transaction.
	BoardBudget = 10 * time.Second
	// DefaultBoardWait is how long a board wait waits when it is given no
	// timeout.
	DefaultBoardWait = 30 * time.Minute
	// MaxBoardWait is the longest timeout a board wait takes.
	MaxBoardWait = 6 * time.Hour
	// DefaultBoardLimit is how many posts a read returns when it is given
	// no limit.
	DefaultBoardLimit = 50
)

var (
	// ErrNotAllowed means a board op's caller is neither a team's boss nor
	// the user's dashboard in its boss's place or tab: workers may only post.
	ErrNotAllowed = errors.New("only a team's boss and the user's dashboard read the board; workers may only post")
	// ErrSuperseded means a later wait replaced this boss's or dashboard's wait.
	ErrSuperseded = errors.New("a later board wait took this one's place")
	// ErrStopping means the daemon stopped while a board wait waited.
	ErrStopping = errors.New("the daemon is stopping")
	// ErrCannotPlace means herdr could not be asked where a caller runs, so
	// it is refused as herdr_failed, not as not_allowed.
	ErrCannotPlace = errors.New("cannot read where the caller runs")
	// A wait must not answer on a stale terminal, even though the caller can retry.
	errBoardTerminal = fmt.Errorf("%w: retry once the poll confirms the caller's terminal", ErrNotReady)
)

// The board ops' refusal codes.
const (
	codeNotAllowed = "not_allowed"
	codeSuperseded = "superseded"
	codeDaemonGone = "daemon_gone"
)

// BoardPeekRequest is board.peek's args: the posts after After, the
// caller's own mark when nil, oldest first, at most Limit.
type BoardPeekRequest struct {
	After *int64 `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// BoardReadRequest is board.read's args: at most Limit posts,
// DefaultBoardLimit when 0. All reads the newest posts, newest first, and
// moves no mark, as the dashboard's panel does; without it the read is
// refused (A81): board read peeks, and marks only what it printed.
type BoardReadRequest struct {
	Limit int  `json:"limit,omitempty"`
	All   bool `json:"all,omitempty"`
}

// BoardPostView is a post as the board ops answer it.
type BoardPostView struct {
	Seq        int64     `json:"seq"`
	ID         string    `json:"id"`
	Channel    string    `json:"channel"`
	AuthorKind string    `json:"author_kind"`
	Author     string    `json:"author"`
	Kind       string    `json:"kind"`
	Subject    string    `json:"subject,omitempty"`
	Worker     string    `json:"worker,omitempty"`
	Body       string    `json:"body"`
	At         time.Time `json:"at"`
}

// BoardReadResult is board.read's answer, and board.peek's: whose board it
// read, as which reader, the posts, how many are left after them (0 for All), and
// the reader's mark and the newest post's seq after the read.
type BoardReadResult struct {
	Project string          `json:"project"`
	Reader  string          `json:"reader"`
	Posts   []BoardPostView `json:"posts"`
	More    int             `json:"more"`
	Mark    int64           `json:"mark"`
	Newest  int64           `json:"newest"`
	After   *int64          `json:"after,omitempty"`
}

// BoardSeenRequest is board.seen's args: every post up to Upto was shown, to
// the boss of BossProject or the user of UserProject when one is given.
type BoardSeenRequest struct {
	Upto        int64   `json:"upto"`
	BossProject *string `json:"boss_project,omitempty"`
	UserProject *string `json:"user_project,omitempty"`
}

// BoardStateResult is board.seen's answer, and board.wait's: where the
// caller stands on its team's board.
type BoardStateResult struct {
	Project string `json:"project"`
	Reader  string `json:"reader"`
	Mark    int64  `json:"mark"`
	Newest  int64  `json:"newest"`
	Unread  int    `json:"unread"`
	// TimedOut says no post came within the wait's timeout.
	TimedOut bool `json:"timed_out,omitempty"`
	// Only a filtered hit carries posts and the inspected page's cutoff.
	Posts   []BoardPostView `json:"posts,omitempty"`
	Through int64           `json:"through,omitempty"`
	More    *int            `json:"more,omitempty"`
}

// BoardWaitRequest is board.wait's args: it answers once the newest post
// is past After, the caller's mark when nil, so a post made between a read
// and the next wait is never missed; or once Timeout passes,
// DefaultBoardWait when 0, at most MaxBoardWait.
type BoardWaitRequest struct {
	After   *int64        `json:"after,omitempty"`
	Timeout time.Duration `json:"timeout,omitempty"`
	// Skip filters from the boss mark, including an explicit empty list.
	Skip *[]string `json:"skip,omitempty"`
	// Wake names the Claude process or session (A90). Its wait stands
	// behind the boss's own. After is then the newest post Claude needs
	// no more reminder of, nil as it starts, to be told of every unread post.
	Wake string `json:"wake,omitempty"`
}

// boardCaller is where a board op's caller runs: the team whose board it
// reads, as which reader, and from which pane.
type boardCaller struct {
	Project string
	Reader  string
	Pane    string
	// Session holds the hook's Wake key (A90), empty for a manual wait.
	Session string
}

// placer places a board op's caller.
type placer func(ctx context.Context, p Peer) (boardCaller, error)

// board serves the board ops on st.
type board struct {
	st    *store.Store
	place placer
	waits sync.Map // boardCaller (boss by project and hook, dashboard by pane) to chan struct{}, closed as the wait leaves
	told  sync.Map // project to the newest seq its boss's own wait answered with (A90)
	// delivery is how project's boss gets its mail (A74), for a hook's wait.
	delivery func(project string) notice.Delivery
}

// newBoard serves the board ops on st, each caller placed with place.
func newBoard(st *store.Store, place placer) *board {
	return &board{st: st, place: place}
}

func (b *board) ops() map[string]op {
	ops := map[string]op{
		OpBoardPeek: {run: func(ctx context.Context, args json.RawMessage) (any, error) {
			req := BoardPeekRequest{Limit: DefaultBoardLimit}
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			who, err := b.place(ctx, peerFrom(ctx))
			if err != nil {
				return nil, err
			}
			return b.peek(ctx, who, req.After, false, req.Limit)
		}},
		OpBoardRead: {run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req BoardReadRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return b.read(ctx, req)
		}},
		OpBoardSeen: {run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req BoardSeenRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return b.seen(ctx, req)
		}},
		OpBoardWait: {run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req BoardWaitRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return b.wait(ctx, req)
		}},
	}
	for name, o := range ops {
		o.budget = opBudgets[name]
		o.code = boardCode
		o.attended = name == OpBoardWait
		ops[name] = o
	}
	return ops
}

// boardWaitBudget is a board wait's: its timeout, and an exchange more to
// tell it.
func boardWaitBudget(args json.RawMessage) time.Duration {
	var req BoardWaitRequest
	if json.Unmarshal(args, &req) != nil || req.Timeout <= 0 || req.Timeout > MaxBoardWait {
		return DefaultBoardWait + ioTimeout
	}
	return req.Timeout + ioTimeout
}

// boardCode is the refusal code for a board op's error.
func boardCode(err error) string {
	switch {
	case errors.Is(err, ErrNotAllowed):
		return codeNotAllowed
	case errors.Is(err, ErrSuperseded):
		return codeSuperseded
	case errors.Is(err, ErrStopping):
		return codeDaemonGone
	case errors.Is(err, ErrCannotPlace):
		return codeHerdrFailed
	}
	return workforceCode(err)
}

func (b *board) read(ctx context.Context, req BoardReadRequest) (BoardReadResult, error) {
	if !req.All {
		return BoardReadResult{}, fmt.Errorf("%w: board.read takes only all, and marked nothing; an older command sent this", workforce.ErrBadRequest)
	}
	who, err := b.place(ctx, peerFrom(ctx))
	if err != nil {
		return BoardReadResult{}, err
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultBoardLimit
	}
	return b.peek(ctx, who, nil, true, limit)
}

// peek is board.peek's read for a placed caller, and board.read's with all:
// the one read that moves no mark (store.PeekBoard, #232).
func (b *board) peek(ctx context.Context, who boardCaller, after *int64, newest bool, limit int) (BoardReadResult, error) {
	p, err := b.st.PeekBoard(ctx, who.Project, who.Reader, after, newest, limit)
	if err != nil {
		return BoardReadResult{}, fmt.Errorf("peek at %q's board: %w", who.Project, err)
	}
	return BoardReadResult{Project: who.Project, Reader: who.Reader, Posts: boardPostViews(p.Posts), More: p.More, Mark: p.Mark, Newest: p.Newest, After: p.After}, nil
}

func boardPostViews(posts []store.BoardPost) []BoardPostView {
	views := make([]BoardPostView, 0, len(posts))
	for _, p := range posts {
		views = append(views, BoardPostView{
			Seq: p.Seq, ID: p.ID, Channel: p.Channel, AuthorKind: p.Author.Kind, Author: p.Author.ID,
			Kind: p.Kind, Subject: p.Subject, Worker: p.Worker, Body: p.Body, At: p.At,
		})
	}
	return views
}

// seen moves the caller's own mark to req.Upto, only forward and never past
// the newest post (store.MarkSeen), and answers where the caller then
// stands: the dashboard placed as the user moves only the user's mark.
func (b *board) seen(ctx context.Context, req BoardSeenRequest) (BoardStateResult, error) {
	if req.Upto < 0 {
		return BoardStateResult{}, fmt.Errorf("%w: upto %d", workforce.ErrBadRequest, req.Upto)
	}
	who, err := b.place(ctx, peerFrom(ctx))
	if err != nil {
		return BoardStateResult{}, err
	}
	for reader, project := range map[string]*string{store.ReaderBoss: req.BossProject, store.ReaderUser: req.UserProject} {
		if project != nil && (who.Reader != reader || who.Project != *project) {
			return BoardStateResult{}, ErrNotAllowed
		}
	}
	if _, err := b.st.MarkSeen(ctx, who.Project, who.Reader, req.Upto); err != nil {
		return BoardStateResult{}, fmt.Errorf("mark %q's board seen: %w", who.Project, err)
	}
	return b.state(ctx, who)
}

func (b *board) state(ctx context.Context, who boardCaller) (BoardStateResult, error) {
	st, err := b.st.BoardStatus(ctx, who.Project, who.Reader)
	if err != nil {
		return BoardStateResult{}, fmt.Errorf("read %q's board: %w", who.Project, err)
	}
	return BoardStateResult{Project: who.Project, Reader: who.Reader, Mark: st.Mark, Newest: st.Newest, Unread: st.Unread}, nil
}

// placeWait places a wait's caller, a hook's only as a boss whose mail is
// posted on the board: a typed one's is ErrNotAllowed, and one whose agent
// the daemon has not seen yet ErrNotReady (A74, A90).
func (b *board) placeWait(ctx context.Context, hook bool) (boardCaller, error) {
	who, err := b.place(ctx, peerFrom(ctx))
	if err != nil || !hook {
		return who, err
	}
	switch mode := b.delivery(who.Project); {
	case who.Reader != store.ReaderBoss || mode == notice.DeliverTyped:
		return who, ErrNotAllowed
	case mode == notice.DeliverHeld:
		return who, ErrNotReady
	}
	return who, nil
}

// wait answers once a post past req.After is on the caller's board, at
// once if one is there already, or once req's timeout passes, counted from
// the op's start, so a slow first placement still ends inside the op's budget. It
// places the caller again before it answers, but for a hook's timeout. A
// later wait for the same boss or dashboard ends it (ErrSuperseded), and so does the
// daemon stopping (ErrStopping): the server closes only once every op
// answered. A hook's (Wake) has a place of its own for each key: it
// stands behind the boss's own wait, looks again once that ended, and answers
// only for posts neither was told of, its caller placed again (A90).
func (b *board) wait(ctx context.Context, req BoardWaitRequest) (BoardStateResult, error) {
	switch {
	case req.Timeout < 0 || req.Timeout > MaxBoardWait:
		return BoardStateResult{}, fmt.Errorf("%w: a timeout of %s: want up to %s", workforce.ErrBadRequest, req.Timeout, MaxBoardWait)
	case req.After != nil && *req.After < 0:
		return BoardStateResult{}, fmt.Errorf("%w: after %d", workforce.ErrBadRequest, *req.After)
	case req.Skip != nil && (req.After != nil || req.Wake != "" || !notice.ValidSkip(*req.Skip)):
		return BoardStateResult{}, fmt.Errorf("%w: skip requires distinct routine kinds and no after", workforce.ErrBadRequest)
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = DefaultBoardWait
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	who, err := b.placeWait(ctx, req.Wake != "")
	if err != nil {
		return BoardStateResult{}, err
	}
	if req.Skip != nil && who.Reader != store.ReaderBoss {
		return BoardStateResult{}, ErrNotAllowed
	}
	key := boardCaller{Reader: who.Reader, Pane: who.Pane}
	if who.Reader == store.ReaderBoss {
		key = boardCaller{Reader: who.Reader, Project: who.Project, Session: req.Wake}
	}
	gone := make(chan struct{})
	if old, ok := b.waits.Swap(key, gone); ok {
		close(old.(chan struct{}))
	}
	defer func() {
		if b.waits.CompareAndDelete(key, gone) {
			close(gone)
		}
	}()
	if req.Skip != nil {
		res, err := b.filtered(ctx, who, *req.Skip, gone, timer.C)
		if ctx.Err() != nil {
			return BoardStateResult{}, ErrStopping
		}
		if res.Through > 0 {
			b.told.Store(who.Project, res.Through)
		}
		return res, err
	}
	for {
		changed := b.st.BoardChanged()
		st, err := b.state(ctx, who)
		switch {
		case err != nil && ctx.Err() != nil:
			// The daemon stopping cut the read short.
			return BoardStateResult{}, fmt.Errorf("%w: %w", ErrStopping, err)
		case err != nil:
			return BoardStateResult{}, err
		}
		after := st.Mark
		if req.After != nil {
			after = *req.After
		}
		if req.Wake != "" {
			// An own wait stores what it told before it leaves, so it is
			// looked for first.
			own, waits := b.waits.Load(boardCaller{Reader: who.Reader, Project: who.Project})
			switch {
			case waits:
				changed, after = own.(chan struct{}), st.Newest
			case req.After != nil:
				// A restore can put the board behind the hook's note.
				// If a post already reused that exact number before our
				// first look, it stays on the board but only the next
				// post or session start wakes the boss (#425).
				if after > st.Newest {
					after, req.After = 0, new(int64)
				}
				told, _ := b.told.LoadOrStore(who.Project, int64(0))
				after = max(after, st.Mark, told.(int64))
			}
			req.After = cmp.Or(req.After, new(int64))
		}
		if current, _ := b.waits.Load(key); current != gone {
			return BoardStateResult{}, ErrSuperseded
		}
		if st.Newest > after {
			if req.Wake != "" {
				now, err := b.placeWait(ctx, true)
				if err == nil && now != who {
					err = ErrNotReady // its pane is another now: the hook asks again
				}
				return st, err
			}
			if err := b.stillPlaced(ctx, who, gone); err != nil {
				return BoardStateResult{}, err
			}
			if who.Reader == store.ReaderBoss {
				b.told.Store(who.Project, st.Newest)
			}
			return st, nil
		}
		select {
		case <-changed:
		case <-gone:
			return BoardStateResult{}, ErrSuperseded
		case <-timer.C:
			// A hook's next ask places it, and a refusal here would end the hook.
			if req.Wake == "" {
				if err := b.stillPlaced(ctx, who, gone); err != nil {
					return BoardStateResult{}, err
				}
			}
			st.TimedOut = true
			return st, nil
		case <-ctx.Done():
			return BoardStateResult{}, fmt.Errorf("%w: %w", ErrStopping, ctx.Err())
		}
	}
}

// paneProber is what placing a caller asks herdr.
type paneProber interface {
	GetPane(ctx context.Context, paneID string) (herdr.PaneInfo, error)
	GetAgent(ctx context.Context, target string) (herdr.Agent, error)
	ListAgents(ctx context.Context) ([]herdr.AgentInfo, error)
	ListPanes(ctx context.Context) ([]herdr.PaneInfo, error)
	PaneProcessInfo(ctx context.Context, paneID string) (herdr.ProcessInfo, error)
}

// newBoardOps are the board ops on st, each caller placed in the team
// poll's last model (view) by its processes, as herdr's client and the
// OS's process table tell them (A60). delivery is how a team's boss gets its
// mail.
func (o Options) newBoardOps(st *store.Store, view func() (*team.Model, map[string]string), delivery func(string) notice.Delivery) map[string]op {
	c, _ := o.Herdr.(herdr.Client)
	b := newBoard(st, placeBoardCaller(view, c, report.SystemStat(), os.Getuid()))
	b.delivery = delivery
	return b.ops()
}

// placeBoardCaller places a caller (A60): in a team's boss place, for a tabs
// team each pane of its tab but the dashboard's split or a live worker's, it reads
// as the boss subject to the name check below. In that place or the boss's
// tab, the foreground dashboard reads as the user. A dashboard
// started in an unlabelled split can be among the boss's panes. Anything else is
// ErrNotAllowed, a caller the kernel told nothing of or that runs as
// another user included: the check fails closed. Its process is matched to
// a pane by its lineage, read through stat with no anchors, since an
// anchor would come from the caller's own environment, which it writes.
func placeBoardCaller(view func() (*team.Model, map[string]string), c paneProber, stat report.StatFunc, uid int) placer {
	return func(ctx context.Context, p Peer) (boardCaller, error) {
		switch {
		case !p.Known || stat == nil:
			return boardCaller{}, fmt.Errorf("%w: nothing tells which process is asking", ErrNotAllowed)
		case int64(p.UID) != int64(uid):
			return boardCaller{}, fmt.Errorf("%w: the caller runs as another user", ErrNotAllowed)
		}
		m, bosses := view()
		if m == nil {
			return boardCaller{}, fmt.Errorf("%w: the team poll has no model to place the caller in", ErrNotReady)
		}
		lineage := report.ReadLineage(p.PID, stat)
		var failed error
		type probed struct{ in, dashboard bool }
		probes := map[string]probed{}
		probe := func(pane string) probed {
			if got, ok := probes[pane]; ok {
				return got
			}
			var got probed
			if info, err := c.PaneProcessInfo(ctx, pane); err != nil {
				failed = fmt.Errorf("%w: pane %s's processes: %w", ErrCannotPlace, pane, err)
			} else {
				got = probed{in: lineage.RunsIn(info), dashboard: runsDashboard(info)}
			}
			probes[pane] = got
			return got
		}
		// A new workspace may reuse both pane and tab IDs (A35). Check
		// after matching the caller's process, including a dashboard split.
		confirm := func(who boardCaller) (boardCaller, error) {
			pane, err := c.GetPane(ctx, who.Pane)
			if err != nil || pane.PaneID != who.Pane || pane.TerminalID == "" || pane.TerminalID != m.PaneTerminals[who.Pane] {
				return boardCaller{}, errBoardTerminal
			}
			return who, nil
		}
		for _, pr := range m.Projects {
			for _, b := range pr.Boss {
				switch got := probe(b.Pane.ID); {
				case got.in && got.dashboard:
					return confirm(boardCaller{Project: pr.Name, Reader: store.ReaderUser, Pane: b.Pane.ID})
				case got.in && !b.Bound: // a live worker's pane is not the boss's (#264)
					if m.WorkerRowsUnread {
						return boardCaller{}, fmt.Errorf("%w: the team poll could not read the worker rows", ErrNotReady)
					}
					if m.MaybeWorker[b.Pane.ID] {
						return boardCaller{}, fmt.Errorf("%w: pane %s may be a live worker's", ErrNotReady, b.Pane.ID)
					}
					// Check the name even for a shell. Detection can lag a split (#365).
					other := func(w team.Worker) bool { return !w.Bound && w.Pane.ID != b.Pane.ID }
					who := boardCaller{Project: pr.Name, Reader: store.ReaderBoss, Pane: b.Pane.ID}
					if !slices.ContainsFunc(pr.Boss, other) {
						return confirm(who)
					}
					boss := bosses[pr.Name]
					holder, err := c.GetAgent(ctx, boss)
					if err != nil && !errors.Is(err, herdr.ErrAgentNotFound) {
						agents, listErr := c.ListAgents(ctx)
						// If both calls fail, a shell split alone must not lock the boss out.
						if listErr != nil && slices.ContainsFunc(pr.Boss, func(w team.Worker) bool { return other(w) && w.Pane.IsAgent() }) {
							return boardCaller{}, fmt.Errorf("%w: retry once herdr can find %s: %w", ErrNotReady, boss, err)
						}
						if i := slices.IndexFunc(agents, func(a herdr.AgentInfo) bool { return a.Name == boss }); i >= 0 {
							holder.PaneID = agents[i].PaneID
						}
					}
					if slices.ContainsFunc(pr.Boss, func(w team.Worker) bool { return other(w) && w.Pane.ID == holder.PaneID }) {
						return boardCaller{}, fmt.Errorf("%w: another session holds %q in pane %q", ErrNotAllowed, boss, holder.PaneID)
					}
					return confirm(who)
				}
			}
		}
		panes, err := c.ListPanes(ctx)
		if err != nil {
			return boardCaller{}, fmt.Errorf("%w: the panes: %w", ErrCannotPlace, err)
		}
		for _, pr := range m.Projects {
			for _, b := range pr.Boss {
				for _, pane := range panes {
					if b.Pane.TabID == "" || pane.TabID != b.Pane.TabID {
						continue
					}
					if got := probe(pane.PaneID); got.in && got.dashboard {
						return confirm(boardCaller{Project: pr.Name, Reader: store.ReaderUser, Pane: pane.PaneID})
					}
				}
			}
		}
		if failed != nil {
			return boardCaller{}, failed
		}
		if len(m.MissingLabels) > 0 {
			callers := slices.DeleteFunc(slices.Clone(panes), func(p herdr.PaneInfo) bool { return !probe(p.PaneID).in })
			if failed == nil && len(callers) == 1 && m.MissingLabels[callers[0].TabID] != "" {
				return boardCaller{}, fmt.Errorf("%w: %s", ErrNotAllowed, workforce.MissingLabel(m.MissingLabels[callers[0].TabID]))
			}
		}
		return boardCaller{}, fmt.Errorf("%w: the caller runs in no team's boss place, nor in the dashboard in a boss's place or tab", ErrNotAllowed)
	}
}

// runsDashboard reports whether a pane's foreground runs the plugin's
// dashboard, as its manifest's pane and team up start it.
func runsDashboard(info herdr.ProcessInfo) bool {
	return slices.ContainsFunc(info.ForegroundProcesses, func(p herdr.Process) bool {
		return len(p.Argv) >= 2 && filepath.Base(p.Argv[0]) == "herdr-agentisan" && p.Argv[1] == "dashboard"
	})
}

// fillBoardUnread gives s the user's unread count on project's board (A60),
// for the dashboard's header and the tab bar, making s a project when it
// reports none; no post goes in a snapshot, which any pane can read. A read
// that fails reports none, and is logged.
func (o Options) fillBoardUnread(ctx context.Context, st *store.Store, project string, s *snapshot.Snapshot) {
	b, err := st.BoardStatus(ctx, project, store.ReaderUser)
	if err != nil {
		o.warnUnlessStopping(ctx, err, "board: read the user's unread count; the snapshot reports none")
		return
	}
	if b.Unread == 0 {
		return
	}
	if s.Project == nil {
		s.Project = &snapshot.Project{}
	}
	s.Project.BoardUnread = b.Unread
}
