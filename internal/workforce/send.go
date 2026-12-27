package workforce

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// Send's refusals (ADR-001 A30).
var (
	// ErrUnknownRecipient means send's recipient is no live worker and no
	// configured team's boss, or is boss from a sender in no team.
	ErrUnknownRecipient = errors.New("no such recipient")
	// ErrUnknownSender means nothing tells who is sending: no pane of the
	// caller is confirmed and no live row has its HERDR_AGENTISAN_WORKER,
	// so a notice about the message would have nowhere to go.
	ErrUnknownSender = errors.New("no sender can be found")
)

// FileHint tells a sender how to send an oversized brief.
const FileHint = ". Save the original brief in a shared file and run herdr-agentisan send <to> --file <path>"

// BossAlias is the recipient that means the sender's own team's boss (UQ2).
const BossAlias = "boss"

// WorkerEnv names the variable a spawned worker's shell carries its logical
// id in (A23).
const WorkerEnv = "HERDR_AGENTISAN_WORKER"

// FileReference streams a shared regular file and returns its send body.
func FileReference(name string) (string, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0) // #nosec G304 -- the sender names the file with --file for read-only hashing.
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	defer f.Close() //nolint:errcheck // read only
	var before, after unix.Stat_t
	err = unix.Fstat(int(f.Fd()), &before)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	if before.Mode&unix.S_IFMT != unix.S_IFREG {
		return "", fmt.Errorf("%w: expected a regular file", ErrBadRequest)
	}
	if !filepath.IsAbs(name) {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrBadRequest, err)
		}
		// The working directory can itself contain symlinks. Join would
		// clean away a link followed by .. before we could resolve it.
		name = wd + "/" + name
	}
	path, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	if !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl) {
		return "", fmt.Errorf("%w: need a UTF-8 path without controls", ErrBadRequest)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	err = unix.Stat(path, &after)
	if err != nil || before.Dev != after.Dev || before.Ino != after.Ino ||
		before.Size != n || after.Size != n || before.Mtim != after.Mtim || before.Ctim != after.Ctim {
		return "", fmt.Errorf("%w: file changed while hashing", ErrBadRequest)
	}
	quoted, _ := json.Marshal(path)
	body := fmt.Sprintf(`File {"path":%s,"bytes":%d,"sha256":"%x"}`, quoted, n, hash.Sum(nil))
	if err := store.CheckBody(body); err != nil {
		return "", fmt.Errorf("%w: use a shorter file path: %w", ErrBadRequest, err)
	}
	return body, nil
}

// SendRequest is send: Body, from the command's caller to To.
type SendRequest struct {
	MessageID string        `json:"message_id,omitempty"`
	Prove     MessageCaller `json:"-"`
	// To is a worker's logical id, a team's boss by the name herdr knows it
	// by, or BossAlias.
	To   string `json:"to"`
	Body string `json:"body"`
	// CallerPane is the current id of the pane the command runs in, as
	// FindCallerPane confirmed it, or "".
	CallerPane string `json:"caller_pane,omitempty"`
	// Worker is the command's HERDR_AGENTISAN_WORKER, or "". It names the
	// sender only when no pane is confirmed and a live row has that id.
	Worker string `json:"worker,omitempty"`
}

// Party is one end of a message: its kind, worker, boss or pane, and id.
type Party struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// SendResult is send's answer: the message queued, and whom the daemon took
// it to be to and from.
type SendResult struct {
	ID    string `json:"id"`
	State string `json:"state"`
	To    Party  `json:"to"`
	From  Party  `json:"from"`
	// Warnings describe name mismatches, held boss mail or refused board access.
	Warnings []string `json:"warnings,omitempty"`
	// Queued is when the message was queued, its row's created time: its
	// queued event's time, not part of the answer.
	Queued time.Time `json:"-"`
}

// MessageCaller places the daemon's socket peer in the layout of this op.
type MessageCaller func([]herdr.PaneInfo) (string, error)

type messageView struct {
	layout layout
	teams  []settings.Team
	placed []placed
	rows   []store.Worker
	from   store.Address
	home   *settings.Team
	origin store.Origin
}

func (s *Service) messageView(ctx context.Context, req SendRequest) (messageView, error) {
	teams, err := s.teams()
	if err != nil {
		return messageView{}, err
	}
	l, err := s.readLayout(ctx)
	if err != nil {
		return messageView{}, err
	}
	if req.MessageID != "" {
		if req.Prove == nil {
			return messageView{}, ErrUnknownSender
		}
		req.CallerPane, err = req.Prove(l.Panes)
		if err != nil {
			return messageView{}, err
		}
	}
	rows, err := s.Store.Workers(ctx)
	if err != nil {
		return messageView{}, fmt.Errorf("read workers: %w", err)
	}
	v := messageView{layout: l, teams: teams, placed: teamsIn(teams, l, rows), rows: rows}
	v.from, v.home, err = sender(req, v.placed, l, rows)
	if v.home != nil {
		v.origin.Project = v.home.Project
	}
	if v.from.Kind == store.KindWorker {
		w := rows[slices.IndexFunc(rows, func(w store.Worker) bool { return w.LogicalID == v.from.ID })]
		v.origin = store.Origin{Project: w.Project, Generation: w.Generation, Terminal: w.TerminalID}
	}
	return v, err
}

// MessageStatus reads by ID without invoking the delivery path.
func (s *Service) MessageStatus(ctx context.Context, id string, prove MessageCaller) (store.MessageStatus, error) {
	if !store.ValidMessageID(id) {
		return store.MessageStatus{}, fmt.Errorf("%w: invalid message ID", ErrBadRequest)
	}
	v, err := s.messageView(ctx, SendRequest{MessageID: id, Prove: prove})
	if err != nil {
		return store.MessageStatus{}, err
	}
	return s.Store.MessageStatus(ctx, id, v.from, v.origin) //nolint:wrapcheck // preserve the store's generic refusal
}

// Send queues req.Body from the caller to req.To, both read from one read of
// herdr's layout and the workers rows (A35: an op acts only on what it read
// together). The sender is, in order (B4): the worker a live row binds to
// the caller pane's terminal; a team's boss, on a pane in that team's boss
// place if permitted by #365, else a pane by terminal (B3). Herdr reissues
// pane ids but never terminals. With no pane confirmed it is the worker
// req.Worker names, if a live row has that id, else ErrUnknownSender. The
// recipient BossAlias is the sender's own team's boss.
func (s *Service) Send(ctx context.Context, req SendRequest) (SendResult, error) {
	if req.To == "" {
		return SendResult{}, fmt.Errorf("%w: no recipient", ErrBadRequest)
	}
	v, err := s.messageView(ctx, req)
	if err != nil {
		return SendResult{}, err
	}
	placedTeams := v.placed
	to, err := recipient(req.To, v.home, v.teams, v.rows)
	if err != nil {
		return SendResult{}, err
	}
	m, err := s.Store.SendFrom(ctx, to, v.from, req.Body, s.now(), req.MessageID, v.origin)
	if errors.Is(err, store.ErrTooLarge) {
		return SendResult{}, fmt.Errorf("queue the message: %w%s", err, FileHint)
	}
	if errors.Is(err, store.ErrNotBound) {
		return SendResult{}, fmt.Errorf("%w: %w", ErrUnknownRecipient, err)
	}
	if err != nil {
		return SendResult{}, fmt.Errorf("queue the message: %w", err)
	}
	res := SendResult{ID: m.ID, State: m.State, To: Party(m.To), From: Party(m.From), Queued: m.CreatedAt}
	// Read after the queue, so the count includes this message.
	if i := slices.IndexFunc(placedTeams, func(p placed) bool { return tabsOf(p.Team).BossTab() == to.ID }); to.Kind == store.KindBoss && i >= 0 {
		res.Warnings = s.bossUnnamed(ctx, placedTeams[i].Team, placedTeams[i].pr)
	} else if to.Kind == store.KindWorker {
		res.Warnings = v.layout.workerNameWarnings(v.rows, m.Project, &m)
	}
	return res, nil
}

// workerNameWarnings checks the project's live bindings in logical id order.
// For send, only the binding the store actually queued the message for counts.
// A terminal identifies the pane, never the session now running there.
func (l layout) workerNameWarnings(rows []store.Worker, project string, sent *store.Message) []string {
	bound := l.BoundWorkers(rows)
	var warnings []string
	for _, r := range rows {
		if r.Project != project || r.Status != store.StatusActive || r.HandoffPending {
			continue
		}
		id := r.LogicalID
		if sent != nil && (sent.To.ID != id || sent.Generation != r.Generation) {
			continue
		}
		w, ok := bound[id]
		// A move, exit or pane ID reuse can separate pane.list and agent.list.
		if !ok || w.NamedFor(id) || !slices.ContainsFunc(l.Agents, func(a herdr.AgentInfo) bool {
			return a.PaneID == w.Pane.ID && a.TerminalID == r.TerminalID
		}) {
			continue
		}
		msg := fmt.Sprintf("Messages for %s wait while the agent on its bound pane lacks that name.", id)
		if w.Pane.Name == "" && safeWorkerName(id) && !slices.ContainsFunc(l.Agents, func(a herdr.AgentInfo) bool { return a.Name == id }) {
			msg += fmt.Sprintf(" Only if you verify that this unnamed session belongs to %[1]s and the name is still free, replace <pane> with its current pane ID and run herdr agent rename <pane> %[1]s", id)
		}
		warnings = append(warnings, msg)
	}
	return warnings
}

// safeWorkerName checks the command argument independently of tab placement.
// Store ids can contain shell punctuation. Use the spawn and tab grammars.
func safeWorkerName(id string) bool {
	short, _, _ := strings.Cut(id, "-")
	_, worker := (team.Tabs{Short: short}).Type(id)
	return worker && agentName.MatchString(id)
}

// placed is a configured team and its project in the model one read builds.
type placed struct {
	settings.Team
	pr team.Project
}

// teamsIn places every team in l.
func teamsIn(teams []settings.Team, l layout, rows []store.Worker) []placed {
	out := make([]placed, 0, len(teams))
	for _, t := range teams {
		p := placed{Team: t}
		m := team.Build(l.Layout, l.resolver(t), rows)
		if i := slices.IndexFunc(m.Projects, func(pr team.Project) bool { return pr.Name == t.Project }); i >= 0 {
			p.pr = m.Projects[i]
		}
		out = append(out, p)
	}
	return out
}

// sender is who sends, and the team it belongs to, nil for none (see Send).
func sender(req SendRequest, teams []placed, l layout, rows []store.Worker) (store.Address, *settings.Team, error) {
	pane, ok := l.pane(req.CallerPane)
	if !ok || pane.TerminalID == "" {
		if req.MessageID != "" {
			return store.Address{}, nil, fmt.Errorf("%w: cannot prove the caller's pane for this message ID", ErrUnknownSender)
		}
		i := slices.IndexFunc(rows, func(r store.Worker) bool { return req.Worker != "" && r.LogicalID == req.Worker })
		if i < 0 {
			return store.Address{}, nil, fmt.Errorf("%w: run send from a herdr pane: no pane of the caller is confirmed, and no live worker has the id in HERDR_AGENTISAN_WORKER (%q)", ErrUnknownSender, req.Worker)
		}
		return store.Address{Kind: store.KindWorker, ID: rows[i].LogicalID}, teamOf(teams, rows[i].Project), nil
	}
	if i := slices.IndexFunc(rows, func(r store.Worker) bool { return r.TerminalID == pane.TerminalID }); i >= 0 {
		return store.Address{Kind: store.KindWorker, ID: rows[i].LogicalID}, teamOf(teams, rows[i].Project), nil
	}
	for i, t := range teams {
		if j := slices.IndexFunc(t.pr.Boss, func(w team.Worker) bool { return w.Pane.ID == pane.PaneID }); j >= 0 {
			boss, from := tabsOf(t.Team).BossTab(), t.pr.Boss[j].Pane
			other := func(w team.Worker) bool { return !w.Bound && w.Pane.ID != from.ID }
			if from.Name != boss && slices.ContainsFunc(t.pr.Boss, other) {
				if k := slices.IndexFunc(t.pr.Boss, func(w team.Worker) bool { return other(w) && w.Pane.Name == boss }); k >= 0 {
					return store.Address{}, nil, fmt.Errorf("%w: another session holds %q in pane %q", ErrUnknownSender, boss, t.pr.Boss[k].Pane.ID)
				}
				return store.Address{}, nil, fmt.Errorf("%w: no unbound pane here holds %q. Run: herdr agent rename %s %s",
					ErrUnknownSender, boss, unnamedPane, boss)
			}
			return store.Address{Kind: store.KindBoss, ID: boss}, &teams[i].Team, nil
		}
	}
	return store.Address{Kind: store.KindPane, ID: pane.TerminalID}, teamOfPane(teams, pane), nil
}

// teamOf is project's team, nil when none is configured.
func teamOf(teams []placed, project string) *settings.Team {
	for i := range teams {
		if teams[i].Project == project {
			return &teams[i].Team
		}
	}
	return nil
}

// teamOfPane is the team whose workspaces hold pane, nil for none.
func teamOfPane(teams []placed, pane herdr.PaneInfo) *settings.Team {
	for i := range teams {
		if slices.Contains(teams[i].pr.Workspaces, pane.WorkspaceID) {
			return &teams[i].Team
		}
	}
	return nil
}

// recipient is the address to means (UQ2): BossAlias, the sender's home
// team's boss; a configured team's boss by its name; else a worker, which
// needs a live row (UQ1).
func recipient(to string, home *settings.Team, teams []settings.Team, rows []store.Worker) (store.Address, error) {
	if to == BossAlias {
		if home == nil {
			return store.Address{}, fmt.Errorf("%w: %s is the sender's own team's boss, and the sender is in no team; name the boss, such as <short>-boss", ErrUnknownRecipient, BossAlias)
		}
		return store.Address{Kind: store.KindBoss, ID: tabsOf(*home).BossTab()}, nil
	}
	if slices.ContainsFunc(teams, func(t settings.Team) bool { return tabsOf(t).BossTab() == to }) {
		return store.Address{Kind: store.KindBoss, ID: to}, nil
	}
	if !slices.ContainsFunc(rows, func(r store.Worker) bool { return r.LogicalID == to }) {
		return store.Address{}, fmt.Errorf("%w: no live worker has the id %q, and no team's boss is named so; a worker not spawned with worker spawn has none, so use herdr agent prompt", ErrUnknownRecipient, to)
	}
	return store.Address{Kind: store.KindWorker, ID: to}, nil
}
