package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/abanna/herdr-agentisan/internal/debugger"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/routing"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/telemetry"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// The workforce ops (ADR-001 D11, A23). Each takes its request as args and
// has a budget of its own, past the 5 s exchange every other op fits in.
const (
	OpTeamCheck    = "team.check"
	OpTeamStatus   = "team.status"
	OpTeamUp       = "team.up"
	OpWorkerCtx    = "worker.ctx"
	OpWorkerSpawn  = "worker.spawn"
	OpWorkerRetire = "worker.retire"
	// OpSend queues a message (A30).
	OpSend = "send"
	// OpMessageStatus reads one message without initiating delivery.
	OpMessageStatus = "message.status"
	// OpHandoffReady writes a worker's handoff token (A33).
	OpHandoffReady = "handoff.ready"
	// OpHandoffAck completes a worker's rotation onto its replacement (A33
	// part 2b-1).
	OpHandoffAck = "handoff.ack"
)

// The workforce ops' budgets. A command waits at most NotReadyWindow, its
// op's budget and an exchange (A52), and the skill's wrapper gives it 120 s,
// or 1,800 s for a handoff wait; each sum leaves the wrapper 5 s. So a
// spawn, which waits for agents to start, gets 100 s: 10 + 100 + 5 = 115,
// and team up, which starts a team's, gets a spawn's budget. A handoff
// wait gets 1,500 s.
const (
	StatusBudget  = 10 * time.Second
	SpawnBudget   = 100 * time.Second
	RetireBudget  = 10 * time.Second
	HandoffBudget = 1500 * time.Second
	SendBudget    = 10 * time.Second
	// HandoffReadyBudget is handoff ready's, which waits for nothing.
	HandoffReadyBudget = 10 * time.Second
	// HandoffAckBudget is handoff ack's, which waits for nothing either.
	HandoffAckBudget = 10 * time.Second
)

// notReadyRetry is how long Workforce waits before asking again a daemon
// that answered not_ready.
const notReadyRetry = 100 * time.Millisecond

// NotReadyWindow is how long Workforce goes on asking a daemon that answers
// not_ready (A52). It bounds only the waits between asks: every ask gets
// the op's whole budget and an exchange.
const NotReadyWindow = 10 * time.Second

// opBudgets is each workforce op's budget given its args, the one table the
// server and its client both read.
var opBudgets = map[string]func(json.RawMessage) time.Duration{
	OpTeamCheck:    fixed(45 * time.Second), // four lists, tdaddy and local reads
	OpTeamStatus:   fixed(StatusBudget),
	OpTeamUp:       fixed(SpawnBudget),
	OpWorkerCtx:    fixed(StatusBudget),
	OpWorkerSpawn:  fixed(SpawnBudget),
	OpWorkerRetire: retireBudget,
	OpSend:         fixed(SendBudget),
	OpHandoffReady: fixed(HandoffReadyBudget),
	OpHandoffAck:   fixed(HandoffAckBudget),
	// Read-only message lookup.
	OpMessageStatus: fixed(StatusBudget),
	// The notices ops (A44), which the daemon serves beside the workforce's.
	OpNoticesMute:   fixed(NoticesBudget),
	OpNoticesUnmute: fixed(NoticesBudget),
	OpNoticesList:   fixed(NoticesBudget),
	// The board ops (A60).
	OpBoardPeek: fixed(BoardBudget),
	OpBoardRead: fixed(BoardBudget),
	OpBoardSeen: fixed(BoardBudget),
	OpBoardWait: boardWaitBudget,
}

func fixed(d time.Duration) func(json.RawMessage) time.Duration {
	return func(json.RawMessage) time.Duration { return d }
}

// The refusal codes of the workforce ops, one per workforce sentinel.
var workforceCodes = []struct {
	err  error
	code string
}{
	{ErrNotReady, codeNotReady},
	{workforce.ErrBadRequest, codeBadRequest},
	{workforce.ErrUnknownProject, "unknown_project"},
	{settings.ErrBypassesAgentisan, "bypasses_agentisan"},
	{workforce.ErrConfig, "config_invalid"},
	{workforce.ErrUnknownWorker, "unknown_worker"},
	{workforce.ErrNotAWorker, "not_a_worker"},
	{workforce.ErrSpawnPrompt, "spawn_prompt"},
	{workforce.ErrSpawnFailed, "spawn_failed"}, // before any nested cleanup error
	{workforce.ErrPaneChanged, "pane_changed"},
	{workforce.ErrHandoffPending, "handoff_pending"},
	{workforce.ErrHandoffTimeout, "handoff_timeout"},
	{workforce.ErrNoHandoff, "no_handoff"},
	{store.ErrNoHandoff, "no_handoff"},
	{workforce.ErrHandoffChanged, "handoff_changed"},
	{workforce.ErrStageMismatch, "stage_mismatch"},
	{store.ErrWorkerStarting, "worker_starting"},
	{workforce.ErrUnknownGroup, "unknown_group"},
	{routing.ErrUnknownRole, "unknown_role"},
	{routing.ErrProviderMismatch, "provider_mismatch"},
	{settings.ErrProviderRefused, "provider_refused"},
	{routing.ErrOverrideRefused, "override_refused"},
	{routing.ErrBlocked, "routing_blocked"},
	{workforce.ErrSlotCap, "slot_cap"},
	{workforce.ErrInvalidID, "invalid_id"},
	{workforce.ErrPreflight, "preflight_failed"},
	{workforce.ErrUnknownRecipient, "unknown_recipient"},
	{workforce.ErrUnknownSender, "unknown_sender"},
	{store.ErrIDConflict, "message_id_conflict"},
	{store.ErrNoMessage, "message_unavailable"},
	{store.ErrTooLarge, "too_large"},
	{store.ErrInvalid, codeBadRequest},
	{ErrHerdrGone, "herdr_gone"},
	{workforce.ErrHerdr, codeHerdrFailed},
	{store.ErrStore, codeStoreFailed},
}

const (
	// codeStoreFailed answers an op whose state.db call failed.
	codeStoreFailed = "store_failed"
)

// workforceCode maps a workforce error to its sentinel's refusal code.
func workforceCode(err error) string {
	for _, c := range workforceCodes {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return codeFailed
}

// workforceOps are the workforce ops on svc, and send, which calls queued
// with each message it queues, and handoff ready, which calls marked with
// each mark it changes. Each refuses not_ready until ready is set,
// once the team poll has reconciled the workers rows since the daemon
// started (A35): before that, a worker a live handoff re-keyed reads as a
// pane no row binds, and would send as one.
func workforceOps(svc *workforce.Service, ready *atomic.Bool, queued func(context.Context, workforce.SendResult), marked func(context.Context, workforce.HandoffReadyResult)) map[string]op {
	ops := map[string]op{
		OpTeamCheck: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.CheckRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.Check(ctx, req.Project)
		}},
		OpTeamStatus: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.StatusRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			req.Prove = messageCaller(ctx, svc.Herdr)
			return svc.Status(ctx, req)
		}},
		OpWorkerCtx: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req struct {
				CallerPane string `json:"caller_pane"`
			}
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.WorkerCtx(ctx, req.CallerPane)
		}},
		OpTeamUp: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.UpRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.Up(ctx, req)
		}},
		OpWorkerSpawn: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			// JSON would fold bytes that are not UTF-8 into U+FFFD, and a
			// task packet's assignment is hashed as its bytes (A50).
			if !utf8.Valid(args) {
				return nil, fmt.Errorf("%w: args are not UTF-8", workforce.ErrBadRequest)
			}
			var req workforce.SpawnRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.Spawn(ctx, req)
		}},
		OpWorkerRetire: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.RetireRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.Retire(ctx, req)
		}},
		OpMessageStatus: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req struct{ ID string }
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.MessageStatus(ctx, req.ID, messageCaller(ctx, svc.Herdr))
		}},
		OpSend: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req struct {
				workforce.SendRequest
				ID json.RawMessage `json:"message_id"`
			}
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			if req.ID != nil {
				if json.Unmarshal(req.ID, &req.MessageID) != nil || !store.ValidMessageID(req.MessageID) {
					return nil, fmt.Errorf("%w: invalid message ID", workforce.ErrBadRequest)
				}
				req.Prove = messageCaller(ctx, svc.Herdr)
			}
			res, err := svc.Send(ctx, req.SendRequest)
			if err != nil {
				return nil, err //nolint:wrapcheck // workforce wraps it, and workforceCode maps its sentinel
			}
			queued(ctx, res)
			return res, nil
		}},
		OpHandoffReady: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.HandoffReadyRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			res, err := svc.HandoffReady(ctx, req)
			if err != nil {
				return nil, err //nolint:wrapcheck // workforce wraps it, and workforceCode maps its sentinel
			}
			if res.Changed {
				marked(ctx, res)
			}
			return res, nil
		}},
		OpHandoffAck: {code: workforceCode, run: func(ctx context.Context, args json.RawMessage) (any, error) {
			var req workforce.HandoffAckRequest
			if err := decodeArgs(args, &req); err != nil {
				return nil, err
			}
			return svc.HandoffAck(ctx, req)
		}},
	}
	for name, o := range ops {
		o.budget = opBudgets[name]
		run := o.run
		o.run = func(ctx context.Context, args json.RawMessage) (any, error) {
			if !ready.Load() {
				return nil, fmt.Errorf("%w: the team poll has not reconciled the workers rows since the daemon started", ErrNotReady)
			}
			return run(ctx, args)
		}
		ops[name] = o
	}
	return ops
}

// marked records a handoff mark handoff ready set or cleared as the worker's
// handoff event (A33). o runs the team poll, since only then is there a
// handoff ready op.
func (o Options) marked(ctx context.Context, r workforce.HandoffReadyResult) {
	step := telemetry.HandoffCleared
	if r.Ready {
		step = telemetry.HandoffReady
	}
	o.Team.Events.HandoffStep(ctx, telemetry.Handoff{WorkerID: r.ID, Bound: r.Bound, Project: r.Project, Group: r.Group, PaneID: r.PaneID, Step: step})
}

// retireBudget is a retire's budget: a handoff wait gets HandoffBudget.
func retireBudget(args json.RawMessage) time.Duration {
	var req struct {
		AfterHandoff bool `json:"after_handoff"`
	}
	if json.Unmarshal(args, &req) == nil && req.AfterHandoff {
		return HandoffBudget
	}
	return RetireBudget
}

// OpBudget is how long op may run; zero for an op with no budget of its
// own. A client waits that long, and an exchange more.
func OpBudget(op string, args json.RawMessage) time.Duration {
	if b, ok := opBudgets[op]; ok {
		return b(args)
	}
	return 0
}

// decodeArgs decodes a request's args strictly: a key the op does not take is
// a typo until proven otherwise.
func decodeArgs(args json.RawMessage, out any) error {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: args: %w", workforce.ErrBadRequest, err)
	}
	return nil
}

// newWorkforce is the daemon's workforce service, or nil when the team poll
// is off: every herdr call it makes proves the server's identity first (A3).
// A debugger it spawns may read serverDir, the daemon's own directory
// (A32). A spawn asks Jev with one key cache for the daemon's life (A57).
// Its unnamed-boss warning follows in's delivery (A74, #216).
func (o Options) newWorkforce(st *store.Store, ident Identity, idle *team.IdleClock, starts *team.StartClock, in *inbox, serverDir string) *workforce.Service {
	if o.Team == nil {
		return nil
	}
	return &workforce.Service{
		Herdr:          herdr.Client{SocketPath: o.HerdrSocket, Dialed: o.onServer(ident)},
		Store:          st,
		ConfigDir:      o.Team.ConfigDir,
		Idle:           idle,
		Starts:         starts,
		Delivery:       in.delivery,
		MaybeWorker:    in.maybeWorker,
		Now:            o.Now,
		StartTime:      o.Hooks.StartTime,
		Preflight:      o.Hooks.Preflight,
		CodexHooks:     o.Team.CodexHooks,
		CodexTurnHooks: o.Team.CodexTurnHooks,
		Dashboard:      o.Team.Dashboard,
		Debugger:       debugger.Launch{Root: o.Team.PluginRoot, Bin: o.Team.Binary, ServerDir: serverDir},
		Routed:         o.routed,
		Jev:            jev.Asker{Keys: &jev.Keys{}},
		HandoffSteps:   o.handoffStep,
		BossRoute: func(project string) (string, string, string) {
			// The poll configures names once before readiness. Health reads the live route.
			_, bosses := in.view()
			d := in.deliveries()[project]
			return bosses[project], d.Mode, d.Provider
		},
	}
}

// handoffStep records a step the workforce took a rotation through as the
// worker's handoff event (A33 part 2b-1); the worker has a row, so it is
// bound.
func (o Options) handoffStep(ctx context.Context, s workforce.HandoffStep) {
	o.Team.Events.HandoffStep(ctx, telemetry.Handoff{
		WorkerID: s.ID, Bound: true, Project: s.Project, Group: s.Group, PaneID: s.PaneID, Step: s.Step, OldPane: s.OldPane, Old: s.Old,
	})
}

// routed records a routing decision of a spawn or of one group team up
// fills (A50): one workflow event per worker and a daemon.log line, named for
// the op, with the whole decision, which holds no assignment text. A refusal
// while routing is off is logged only.
func (o Options) routed(ctx context.Context, r workforce.Routed) {
	log := o.Logger.Info().Str("project", r.Project).Str("group", r.Group).Strs("workers", r.IDs)
	if r.Decision == nil {
		log.AnErr("refused", r.Refused).Msg(r.Op + ": routing is off; when on, it would refuse this")
		return
	}
	log.Interface("routing", r.Decision).Msg(r.Op + " routed")
	for _, id := range r.IDs {
		o.Team.Events.WorkerRouted(ctx, id, r.Project, r.Group, *r.Decision)
	}
}

// Workforce runs a workforce op on the daemon at socket with args and returns
// the data of its answer, giving each ask the op's budget and an exchange
// more. A refusal is a RequestError with the op's code. A daemon that has
// not reconciled its workers rows since it started answers not_ready at once
// (A35); Workforce asks again for NotReadyWindow, so a command run just
// after a daemon start waits for its first poll. The window ends only the
// waits between asks, never an ask: one the daemon took may be running its
// op, which a refusal would hide (A52). So a command never waits longer than
// the window, the budget and an exchange, and no ask starts after the
// window. A deadline or a cancel of the caller's own that cuts short an ask
// after a not_ready keeps that refusal only if the dial failed (ErrNotSent).
// Once connected, the ask may have run, so it returns ErrUnavailable (A52).
func Workforce(ctx context.Context, socket, op string, args any) (json.RawMessage, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: encode args: %w", ErrProtocol, op, err)
	}
	wait := OpBudget(op, raw) + ioTimeout
	asking, stop := context.WithTimeout(ctx, NotReadyWindow)
	defer stop()
	var refused error
	// Only send's first dial can get one extra try while the socket comes up.
	// Once connected, only an explicit not_ready permits another ask (A52).
	firstDial := op == OpSend
	for {
		data, err := callWith(ctx, socket, op, raw, wait)
		if refused != nil && errors.Is(err, ErrNotSent) && (ctx.Err() != nil || deadlinePassed(ctx)) {
			return nil, refused
		}
		if errors.Is(err, ErrNotReady) {
			refused = err
		} else if !firstDial || !errors.Is(err, ErrNotSent) ||
			(!errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED)) {
			return data, err
		}
		firstDial = false
		select {
		case <-asking.Done():
		case <-time.After(notReadyRetry):
		}
		// After the select, not in it: a wait that ends as the window does
		// may pick either case.
		if refused == nil && ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotSent, exchangeFailed(ctx, op, ctx.Err()))
		}
		if asking.Err() != nil || (refused == nil && deadlinePassed(asking)) {
			return nil, err
		}
	}
}

// deadlinePassed reports whether ctx's deadline has passed. An exchange's
// socket timeout, set to that deadline, can end a read a moment before the
// context's own timer makes ctx.Err() say so (#90's F1, as herdr's
// pastDeadline for #78's).
func deadlinePassed(ctx context.Context) bool {
	d, ok := ctx.Deadline()
	return ok && !time.Now().Before(d)
}

// messageCaller trusts only the socket peer and a unique process match.
// No environment anchors or caller-supplied pane hints participate.
func messageCaller(ctx context.Context, h herdr.Client) workforce.MessageCaller {
	return func(panes []herdr.PaneInfo) (string, error) {
		p := peerFrom(ctx)
		stat := report.SystemStat()
		if !p.Known || int64(p.UID) != int64(os.Getuid()) || stat == nil {
			return "", workforce.ErrUnknownSender
		}
		lineage := report.ReadLineage(p.PID, stat)
		var found string
		for _, pane := range panes {
			info, err := h.PaneProcessInfo(ctx, pane.PaneID)
			if err != nil {
				return "", fmt.Errorf("%w: probe sender: %w", workforce.ErrHerdr, err)
			}
			if lineage.RunsIn(info) {
				if found != "" || runsDashboard(info) || pane.TerminalID == "" {
					return "", workforce.ErrUnknownSender
				}
				found = pane.PaneID
			}
		}
		return found, nil
	}
}
