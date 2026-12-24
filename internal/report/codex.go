package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strings"
)

// The Codex ctx adapter (ADR-001 A22, A27). Codex runs `report codex` as an
// async PostToolUse, Stop and PostCompact hook and passes the hook's JSON on
// stdin; ctx and the model (A56) keep the token contract Statusline writes
// but for their TTL, CodexCtxTTL.
const (
	// MaxCodexHookBytes bounds the hook payload kept from stdin. A PostToolUse
	// payload carries the tool's input and output, so it can be large; one
	// over the cap reports nothing, and the next hook tries again.
	MaxCodexHookBytes = 4 << 20
	// MaxTranscriptTail bounds how much of the end of the session's rollout
	// is read for its latest token count. Codex writes one after every model
	// response, so it is rarely more than a few kilobytes from the end; the
	// longest rollout line measured was 2.6 MB.
	MaxTranscriptTail = 4 << 20
	// codexBaselineTokens is Codex's BASELINE_TOKENS: context the TUI counts
	// as always in use, taken off both the window and the usage.
	codexBaselineTokens = 12000
	codexAgent          = "codex"
)

var (
	// ErrSubagent means the hook fired inside a Codex or Claude subagent,
	// whose transcript and text are not the pane's session.
	ErrSubagent = errors.New("hook fired inside a subagent")
	// ErrCodexDaemon means a Codex app-server is among the reporting
	// process's ancestors: the session runs in a shared server, not in the
	// pane's own Codex. The hook then carries that server's environment and
	// ancestry, which belong to whichever process started it, so
	// HERDR_PANE_ID and the lineage can both lead to another pane.
	ErrCodexDaemon = errors.New("codex session runs in a shared app-server, not in the pane's codex")
	// ErrHostUnverified means the process hosting the Codex session cannot
	// be checked: no lineage (an OS with no process table reader), no
	// cmdline reader, an ancestor whose cmdline is unreadable (on darwin, one
	// of another user), or one whose pid was reissued mid-check.
	ErrHostUnverified = errors.New("cannot verify which process hosts the codex session")
	// ErrNoCodexHost means no Codex process is among the reporting process's
	// ancestors, as inside Codex's sandbox, whose pid namespace hides them,
	// or for a process that is not Codex's at all.
	ErrNoCodexHost = errors.New("no codex process among the reporting process's ancestors")
	// ErrCodexSandboxed means Codex ran the command in its network sandbox
	// (CODEX_SANDBOX_NETWORK_DISABLED), whose seccomp filter denies every
	// connect, herdr's socket included (A25).
	ErrCodexSandboxed = errors.New("codex ran the command in its network sandbox")
)

// CodexHook is the part of a Codex hook's stdin JSON a report needs.
type CodexHook struct {
	// TranscriptPath is the session's rollout file; empty when Codex keeps
	// none, as for an ephemeral session.
	TranscriptPath string
	// AgentID is set only when the hook fired inside a subagent.
	AgentID string
	// Model is the turn's model, as Codex fills every hook's model field
	// (its turn context's model slug), when ValidModel keeps it; else "".
	Model string
}

// ParseCodexHook reads a Codex hook payload from r, and reads r to its end
// whatever it finds, so Codex's write of the payload always completes rather
// than meeting a closed pipe. (Codex 0.161 tolerates a closed pipe too: a
// broken pipe on a hook's stdin counts as written.) Fields other than
// transcript_path, agent_id and model are Codex's to add or change, and
// ignored; a model that is not a string is no model, as for Statusline.
func ParseCodexHook(r io.Reader) (CodexHook, error) {
	raw, err := readHook(r, MaxCodexHookBytes)
	if err != nil {
		return CodexHook{}, err
	}
	var in struct {
		TranscriptPath *string         `json:"transcript_path"`
		AgentID        *string         `json:"agent_id"`
		Model          json.RawMessage `json:"model"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return CodexHook{}, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	var h CodexHook
	if in.TranscriptPath != nil {
		h.TranscriptPath = *in.TranscriptPath
	}
	if in.AgentID != nil {
		h.AgentID = *in.AgentID
	}
	h.Model = modelOf(in.Model)
	return h, nil
}

// readHook reads a hook payload of at most limit bytes from r, and reads r
// to its end whatever it finds, so the agent's write of the payload always
// completes rather than meeting a closed pipe.
func readHook(r io.Reader, limit int) ([]byte, error) {
	// Run by hand in a pane, stdin is the terminal: reading it would wait
	// for Ctrl-D with nothing on screen to say so.
	if isCharDevice(r) {
		return nil, fmt.Errorf("%w: stdin is a terminal or other character device, not a piped hook payload", ErrMalformed)
	}
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read: %w", ErrMalformed, err)
	}
	if len(raw) > limit {
		// The agent closes stdin once the payload is written and kills a
		// hook that outlives its timeout, so draining ends.
		_, _ = io.Copy(io.Discard, r)
		return nil, fmt.Errorf("%w: hook payload exceeds %d bytes", ErrMalformed, limit)
	}
	return raw, nil
}

// CheckCodexHost returns nil only when every process of the lineage was
// read again, none is a Codex app-server and one is Codex itself: what a
// process run by the pane's own Codex (codex --no-daemon) looks like. A
// lineage through an app-server is ErrCodexDaemon; one with no Codex in it,
// as in Codex's sandbox, is ErrNoCodexHost; one that cannot be checked,
// including a nil lineage, is ErrHostUnverified. Any of them, a report must
// go nowhere.
func (l *Lineage) CheckCodexHost() error {
	if l == nil || l.stat == nil || l.cmdline == nil || len(l.Procs) == 0 {
		return fmt.Errorf("%w: no lineage with a cmdline reader", ErrHostUnverified)
	}
	hosted := false
	for _, p := range l.Procs {
		argv, err := l.cmdline(p.PID)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrHostUnverified, err)
		}
		// The arguments count only if pid is still the process the lineage
		// read: a reissued pid's arguments say nothing about the hook.
		if s, err := l.stat(p.PID); err != nil || s.Start != p.Start {
			return fmt.Errorf("%w: pid %d is no longer the process the lineage read", ErrHostUnverified, p.PID)
		}
		if isAppServer(argv) {
			return fmt.Errorf("%w: pid %d runs %q", ErrCodexDaemon, p.PID, strings.Join(argv, " "))
		}
		hosted = hosted || isCodex(argv)
	}
	if !hosted {
		return fmt.Errorf("%w: lineage %v", ErrNoCodexHost, l.PIDs())
	}
	return nil
}

// isAppServer reports whether argv runs a Codex app-server: the daemon runs
// `codex app-server ...`, and an IDE's server may run it through the node
// launcher, one argument later.
func isAppServer(argv []string) bool {
	return len(argv) > 1 && slices.Contains(argv[1:], "app-server")
}

// isCodex reports whether argv runs Codex: its native binary, named codex,
// or the node launcher running bin/codex (codex.js in some installs).
func isCodex(argv []string) bool {
	if len(argv) > 0 && filepath.Base(argv[0]) == "codex" {
		return true
	}
	if len(argv) > 1 && filepath.Base(argv[0]) == "node" {
		b := filepath.Base(argv[1])
		return b == "codex" || b == "codex.js"
	}
	return false
}

// checkCodex is the check a report run by a Codex tool command must pass
// (A25): none without CODEX_THREAD_ID; under Codex, ErrCodexSandboxed in its
// network sandbox, otherwise CheckCodexHost.
func (p Pane) checkCodex() error {
	if p.CodexThread == "" {
		return nil
	}
	if p.CodexNetworkSandboxed {
		return fmt.Errorf("%w: thread %s", ErrCodexSandboxed, p.CodexThread)
	}
	return p.Lineage.CheckCodexHost()
}

// CheckCallerHost is the check a command must pass before it takes its
// pane's environment, HERDR_PANE_ID and HERDR_AGENTISAN_WORKER, for its own
// (A64). Under the shared app-server both are the session's that started
// the daemon, and while that TUI lives the command's parents run through its
// pane too. So a command run under Codex, one with CODEX_THREAD_ID or whose
// parents run Codex or an app-server, must be run by the pane's own Codex:
// CheckCodexHost over its parents. Any other passes.
//
// The command's own process is left out: its arguments are its caller's
// words, and `send boss app-server` runs no app-server. A parent whose
// arguments cannot be read does not count as Codex, so a lineage with no
// Codex in it, Claude's, is never refused for one another user owns. Codex's
// network sandbox is not refused, as it is for a report (checkCodex): it says
// nothing about which process runs the command, and an escalation Codex
// approved still carries it.
func (p Pane) CheckCallerHost() error {
	parents := p.Lineage.parents()
	if p.CodexThread == "" && !parents.runsCodex() {
		return nil
	}
	return parents.CheckCodexHost()
}

// parents is l without its first process, the one it was read from; nil and
// an empty l stay as they are.
func (l *Lineage) parents() *Lineage {
	if l == nil || len(l.Procs) == 0 {
		return l
	}
	return &Lineage{Procs: l.Procs[1:], stat: l.stat, cmdline: l.cmdline}
}

// runsCodex reports whether a process of l whose arguments can be read runs
// Codex or an app-server. One that cannot be read, or a lineage with no
// reader for them, does not count.
func (l *Lineage) runsCodex() bool {
	if l == nil || l.cmdline == nil {
		return false
	}
	return slices.ContainsFunc(l.Procs, func(p Proc) bool {
		argv, err := l.cmdline(p.PID)
		return err == nil && (isCodex(argv) || isAppServer(argv))
	})
}

// ContextScale puts a token limit and window on the pane's displayed scale.
func ContextScale(agent string, limit, window int64) (int64, int64) {
	if agent == codexAgent {
		return max(0, limit-codexBaselineTokens), window - codexBaselineTokens
	}
	return limit, window
}

// TranscriptContext returns the context use Codex's TUI shows as "Context
// N% used", from the latest token count in the tail of the rollout at path.
// path must be absolute and name a regular file, or a link to one.
func TranscriptContext(path string) (int, error) {
	pct, _, err := transcriptContext(path, nil)
	return pct, err
}

func transcriptContext(path string, observe func([]byte)) (int, int64, error) {
	if !filepath.IsAbs(path) {
		return 0, 0, fmt.Errorf("%w: transcript path %q is not absolute", ErrMalformed, path)
	}
	f, err := openNonBlocking(path)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return 0, 0, fmt.Errorf("%w: stat transcript: %w", ErrMalformed, err)
	}
	if !fi.Mode().IsRegular() {
		return 0, 0, fmt.Errorf("%w: transcript %s is not a regular file", ErrMalformed, path)
	}
	tail, err := readTail(f, fi.Size())
	if err != nil {
		return 0, 0, err
	}
	if observe != nil {
		observe(tail)
	}
	return latestContext(tail)
}

// readTail returns the whole lines among the last MaxTranscriptTail bytes
// of r, which is size bytes long. It reads one byte more, the one before the
// window, to tell whether the window starts a line or cuts one; a cut line
// is left out, never parsed.
func readTail(r io.ReaderAt, size int64) ([]byte, error) {
	start := max(size-MaxTranscriptTail, 0)
	from := max(start-1, 0)
	buf := make([]byte, size-from)
	n, err := r.ReadAt(buf, from)
	// The file can shrink under the read; what was read is still lines.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: read transcript: %w", ErrMalformed, err)
	}
	buf = buf[:n]
	if start > 0 {
		nl := bytes.IndexByte(buf, '\n')
		if nl < 0 {
			return nil, nil
		}
		buf = buf[nl+1:]
	}
	return buf, nil
}

// codexUsage is one token usage record of a Codex token_count event.
type codexUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

// codexTokenInfo is a token_count event's info: the session's cumulative
// usage, the last model response's usage, which is the context in use, and
// the model's usable window.
type codexTokenInfo struct {
	Total  *codexUsage `json:"total_token_usage"`
	Last   *codexUsage `json:"last_token_usage"`
	Window *int64      `json:"model_context_window"`
}

// latestContext scans tail backwards for the newest token count Codex
// recorded with usage, skipping every line that is not one: other events, a
// line still being written, and counts with no info yet.
//
// One deliberate difference from the TUI: when the context overflows, Codex
// records the full window as the session total with nothing else counted
// (fill_to_context_window), and its last usage is whatever the window lacked
// of the old total, usually 0. The TUI then shows almost nothing used just
// as the context fills. A count with that total reads 100 here, the value
// rotation needs, unless a compaction line separates it from the count
// before it: a compaction keeps the total and records the new history's
// estimated size as the last usage, which is then read as usual. A count
// Codex sent again unchanged, as it does when only the rate limits changed,
// is the same count; one with no count before it in the tail reads 100
// (A27).
func latestContext(tail []byte) (int, int64, error) {
	pct := 0
	var overflow *codexTokenInfo // the newest count, when it has the overflow's total
	for _, line := range slices.Backward(bytes.Split(tail, []byte{'\n'})) {
		if overflow != nil && isCompacted(line) {
			return pct, *overflow.Window, nil
		}
		info := tokenCountInfo(line)
		switch {
		case info == nil, overflow != nil && overflow.resentAs(*info):
			continue
		case overflow != nil:
			return 100, *overflow.Window, nil
		}
		var err error
		if pct, err = info.percent(); err != nil {
			return 0, 0, err
		}
		if !info.overflowed() {
			return pct, *info.Window, nil
		}
		overflow = info
	}
	if overflow != nil {
		return 100, *overflow.Window, nil
	}
	return 0, 0, fmt.Errorf("%w: no codex token count in the last %d bytes of the transcript", ErrNoContext, MaxTranscriptTail)
}

// tokenCountInfo returns the info of line when it is a token count Codex
// recorded with usage, and nil for any other line.
func tokenCountInfo(line []byte) *codexTokenInfo {
	if !bytes.Contains(line, []byte(`"token_count"`)) {
		return nil
	}
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			Type string          `json:"type"`
			Info *codexTokenInfo `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Type != "event_msg" || ev.Payload.Type != "token_count" ||
		ev.Payload.Info == nil || ev.Payload.Info.Last == nil {
		return nil
	}
	return ev.Payload.Info
}

// isCompacted reports whether line is the one Codex writes when a
// compaction replaces the history.
func isCompacted(line []byte) bool {
	if !bytes.Contains(line, []byte(`"compacted"`)) {
		return false
	}
	var ev struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &ev) == nil && ev.Type == "compacted"
}

// overflowed reports whether i carries the session total Codex records when
// the context overflows: the window, with nothing else counted.
func (i codexTokenInfo) overflowed() bool {
	return i.Window != nil && i.Total != nil && *i.Total == (codexUsage{TotalTokens: *i.Window})
}

// resentAs reports whether j is i, a count with the overflow's total, sent
// again unchanged: the same window, total and last usage.
func (i codexTokenInfo) resentAs(j codexTokenInfo) bool {
	return j.overflowed() && *j.Window == *i.Window && *j.Last == *i.Last
}

// percent is Codex's "Context N% used" (codex-rs rust-v0.161.0
// tui/src/token_usage.rs): the baseline comes off the window and the usage,
// the REMAINING share is rounded half away from zero, and used is 100 minus
// it. The window is already the model's usable share of its context.
func (i codexTokenInfo) percent() (int, error) {
	if i.Window == nil || *i.Window <= codexBaselineTokens {
		return 0, fmt.Errorf("%w: codex token count has no usable context window", ErrNoContext)
	}
	window := *i.Window
	effective := window - codexBaselineTokens
	// max before subtracting, so an extreme negative count cannot wrap.
	used := max(i.Last.TotalTokens, codexBaselineTokens) - codexBaselineTokens
	remaining := max(effective-used, 0)
	share := min(max(float64(remaining)/float64(effective)*100, 0), 100)
	return 100 - int(math.Round(share)), nil
}

// Codex pushes the ctx token from a Codex hook's payload in r: the latest
// token count in the session's transcript, as the TUI's "Context N% used"
// shows it, set on the pane the session's Codex runs in for CodexCtxTTL, with
// the payload's model and its model_at in the same report (A56). With no
// count, ErrNoContext, it can still push the model and weekly limit. It reads r to its end
// first, then reports nothing outside a pane, from a subagent, from a session
// it cannot place (CheckCodexHost), with neither a count nor a model, or for
// a transcript it cannot read.
//
// One herdr.CallTimeout bounds the herdr calls, finding the pane included.
func Codex(ctx context.Context, rep Reporter, pane Pane, r io.Reader) (Result, error) {
	hook, err := ParseCodexHook(r)
	if pane.SocketPath == "" || pane.PaneID == "" {
		return Result{}, ErrNotInPane
	}
	if err != nil {
		return Result{}, err
	}
	if hook.AgentID != "" {
		return Result{}, fmt.Errorf("%w: agent %s", ErrSubagent, hook.AgentID)
	}
	if err := pane.Lineage.CheckCodexHost(); err != nil {
		return Result{}, err
	}
	rd := Reading{Model: hook.Model}
	rd.Ctx, rd.Window, err = codexContext(hook.TranscriptPath, func(tail []byte) {
		rd.codexWeek = latestWeek(tail, pane.now())
	})
	switch {
	case err == nil:
		rd.HasCtx = true
	case !errors.Is(err, ErrNoContext) || rd.Model == "":
		return Result{}, err
	}
	return push(ctx, rep, pane, rd, CodexCtxTTL)
}

// codexContext is TranscriptContext's count for the rollout at path, and
// ErrNoContext when the session keeps none.
func codexContext(path string, observe func([]byte)) (int, int64, error) {
	if path == "" {
		return 0, 0, fmt.Errorf("%w: the codex session keeps no transcript", ErrNoContext)
	}
	return transcriptContext(path, observe)
}
