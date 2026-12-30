package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ErrPostsWait is BoardWake's answer when posts wait for the boss: its text
// is the line Claude is shown.
var ErrPostsWait = errors.New("[agentisan]")

// WakeRetry is how long BoardWake pauses before it asks again a daemon that
// is not there, or that refused it for now.
const WakeRetry = 10 * time.Second

// readWakeNote reads what hooks of one Claude (or session) share in
// a file: when the newest began, the newest post Claude was told of twice
// and the newest it was told of at all. All are 0 where none can be read.
func readWakeNote(path string) (began, told, heard int64) {
	raw, _ := os.ReadFile(path) // #nosec G304 -- a hash, in the daemon's own directory
	_, _ = fmt.Sscan(string(raw), &began, &told, &heard)
	return began, told, heard
}

// BoardWake waits for a boss's Claude Code hook, whose payload it is given,
// until posts Claude was not told of twice wait on the board at socket (ADR-001
// A90): ErrPostsWait. An idle boss starts no other hook, so it asks again
// after a wait's timeout and after any refusal that can pass, a daemon that is
// not there included. It is nil where there is nothing to wait for: outside
// herdr (no socket), a daemon that serves no team, no boss's pane, a boss whose
// mail is typed, a newer hook of the same Claude, or ctx's end.
// claude names the process by PID and start time. An empty key uses the session.
func BoardWake(ctx context.Context, socket, claude string, payload io.Reader, pause time.Duration) error {
	var hook struct {
		Session string `json:"session_id"`
		Event   string `json:"hook_event_name"`
	}
	if err := json.NewDecoder(payload).Decode(&hook); err != nil || hook.Session == "" || socket == "" {
		return nil //nolint:nilerr // not a hook's call: nothing to tell anyone
	}
	// A hook can outlive /clear, compaction or resume. Use the same key for
	// the wait and its note so the older hook stays gone across restarts.
	key := cmp.Or(claude, hook.Session)
	note := filepath.Join(filepath.Dir(socket), "wake", fmt.Sprintf("%x", sha256.Sum256([]byte(key))))
	last, told, heard := readWakeNote(note)
	if hook.Event == "SessionStart" {
		told, heard = 0, 0
	}
	began := max(time.Now().UnixNano(), last+1) // the clock may have been set back
	_ = os.MkdirAll(filepath.Dir(note), 0o700)
	_ = os.WriteFile(note, fmt.Append(nil, began, " ", told, " ", heard), 0o600)
	req := BoardWaitRequest{Wake: key, After: &told}
	if hook.Event == "SessionStart" {
		req.After = nil
	}
	for replaced := false; ctx.Err() == nil; {
		var st BoardStateResult
		// One ask, not Workforce's many: those are for a command that gives up
		// after NotReadyWindow, and this goes on for as long as it is refused.
		raw, _ := json.Marshal(req)
		data, err := callWith(ctx, socket, OpBoardWait, raw, OpBudget(OpBoardWait, raw)+ioTimeout)
		err = errors.Join(err, json.Unmarshal(data, &st))
		// A restored board starts the reminder count afresh (#425).
		// A wake at the twice-told number also proves the daemon saw
		// a lower one while it waited. A timeout there proves nothing.
		if err == nil && (st.Newest < heard || !st.TimedOut && st.Newest == told) {
			told, heard = 0, 0
		}
		var refused *RequestError
		switch {
		case err == nil && st.TimedOut:
			req.After = &told
			continue
		case err == nil:
			line := fmt.Sprintf("%d unread on your team's board. Run: herdr-agentisan board read", st.Unread)
			// Said once more at the next turn's end if it stays unread: a turn
			// that ran, such as one with a question form open, may drop it.
			if err := os.WriteFile(note, fmt.Append(nil, began, " ", heard, " ", st.Newest), 0o600); err != nil {
				line += fmt.Sprintf(" (said after every turn until you do: %v)", err)
			}
			return fmt.Errorf("%w %s", ErrPostsWait, line)
		case errors.As(err, &refused) && (refused.Code == codeNotAllowed || refused.Code == codeUnknownOp):
			return nil
		}
		// One hook per Claude stays: the one the note names, however late
		// another reached the daemon. Where it names neither, as it could not be
		// written, the one that reached the daemon last. One that a newer hook
		// replaced asks once more, as that one may have died.
		last, _, _ := readWakeNote(note)
		if last > began && replaced || last != began && refused != nil && refused.Code == codeSuperseded {
			return nil
		}
		replaced = last > began
		_ = sleep(ctx, pause)
	}
	return nil
}
