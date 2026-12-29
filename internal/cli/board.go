package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/plugin"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// ErrWaitTimedOut is board wait's error when its timeout passed with no
// post: the command exits 3, to be started again (ADR-001 A60).
var ErrWaitTimedOut = errors.New("no post came before the timeout")

// PrintError prints a command's error as fang does, but a wake's bare: that
// line is what Claude Code hands the boss (ADR-001 A90).
func PrintError(w io.Writer, styles fang.Styles, err error) {
	if errors.Is(err, daemon.ErrPostsWait) {
		_, _ = fmt.Fprintln(w, err)
		return
	}
	fang.DefaultErrorHandler(w, styles, err)
}

// ExitCode is the exit status a command's error ends the process with: 3
// for a board wait that timed out, 2 for a wake with posts waiting, which
// Claude Code wakes the boss for, 1 for any other error, 0 for none.
func ExitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, daemon.ErrPostsWait):
		return 2
	case errors.Is(err, ErrWaitTimedOut):
		return 3
	}
	return 1
}

// newBoardCmd is board (ADR-001 A60): the boss reads its team's board, and
// waits in the background for a post on it. The daemon tells who asks by
// the kernel, never by a flag: only a team's boss, or the user's dashboard
// in its boss's tab, reads; a worker is refused (not_allowed), since
// workers may only post. Like the workforce commands, stdout is exactly one
// JSON object on every path, and it exits 1 when refused.
func newBoardCmd() *cobra.Command {
	return workforceGroup("board", "Read the team's board, or wait for a post on it (the boss and the user only)", newBoardReadCmd(), newBoardPeekCmd(), newBoardWaitCmd())
}

func newBoardReadCmd() *cobra.Command {
	var (
		f     opFlags
		limit int
	)
	c := &cobra.Command{
		Use:   "read",
		Short: "The board's posts you have not read, oldest first, marking them read once printed",
		Long: "Reads your team's board as its boss, or as the user from the dashboard in the\n" +
			"boss's tab: prints the posts after your read mark, oldest first, then moves the\n" +
			"mark past them; more says how many are left. After a failed read, the next one\n" +
			"may show a post again: skip a seq you have seen.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > store.MaxBoardRead {
				return badRequest(cmd, fmt.Errorf("a read of %d posts: want 1 to %d", limit, store.MaxBoardRead))
			}
			return f.runOpThen(cmd, args, daemon.OpBoardPeek, func() (any, error) {
				return daemon.BoardPeekRequest{Limit: limit}, nil
			}, func(socket string, data json.RawMessage) error {
				var page daemon.BoardReadResult
				if err := json.Unmarshal(data, &page); err != nil {
					return fmt.Errorf("read the daemon's answer: %w", err)
				}
				if len(page.Posts) == 0 {
					return nil
				}
				return markPrinted(cmd, socket, page, page.Posts[len(page.Posts)-1].Seq)
			})
		},
	}
	f.add(c, false)
	c.Flags().IntVar(&limit, "limit", daemon.DefaultBoardLimit, fmt.Sprintf("at most this many posts, 1 to %d", store.MaxBoardRead))
	return c
}

func newBoardPeekCmd() *cobra.Command {
	var f opFlags
	var after int64
	var limit int
	c := &cobra.Command{
		Use:   "peek [--after SEQ]",
		Short: "Read posts after your read mark or a seq, oldest first, moving no mark",
		Long: "Reads your team's board after your read mark, or after --after's seq, which may\n" +
			"lie below the mark, oldest first, and moves no mark; it answers the mark too. It\n" +
			"reaches back to the oldest post still kept: posts are kept 30 days and at most\n" +
			"2,000 a team. Page with --after the last seq returned; 200 is the most one page holds,\n" +
			"not how far back it reaches.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > store.MaxBoardRead {
				return badRequest(cmd, fmt.Errorf("a read of %d posts: want 1 to %d", limit, store.MaxBoardRead))
			}
			req := daemon.BoardPeekRequest{Limit: limit}
			if cmd.Flags().Changed("after") {
				if after < 0 {
					return badRequest(cmd, errors.New("--after requires a nonnegative seq"))
				}
				req.After = &after
			}
			return f.runOp(cmd, args, daemon.OpBoardPeek, func() (any, error) { return req, nil })
		},
	}
	f.add(c, false)
	c.Flags().Int64Var(&after, "after", 0, "start after this seq, 0 for the oldest post kept (default: your read mark)")
	c.Flags().IntVar(&limit, "limit", daemon.DefaultBoardLimit, fmt.Sprintf("at most this many posts, 1 to %d", store.MaxBoardRead))
	return c
}

func newBoardWaitCmd() *cobra.Command {
	var (
		f       opFlags
		after   int64
		timeout time.Duration
		skip    []string
		wake    bool
	)
	c := &cobra.Command{
		Use:   "wait",
		Short: "Wait for a post on the board; run it in the background",
		Long: "Answers once a post past --after is on your team's board, at once if one is\n" +
			"there already. --after is your read mark when not given, so a post made between\n" +
			"a read and the next wait is never missed. It exits 3 when --timeout passes with\n" +
			"none: start it again. A later wait for the same boss across panes or the same\n" +
			"dashboard pane ends this one (superseded). A daemon stop ends it (daemon_gone).\n" +
			"A pane that no longer reads this board, as after another took the boss's name,\n" +
			"is refused (not_allowed).\n" +
			"--wake is for a boss's Claude Code hook (README): it waits behind the boss's own wait.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if wake {
				if flags := cmd.Flags(); len(args) > 0 || flags.Changed("after") || flags.Changed("skip") || flags.Changed("timeout") {
					return badRequest(cmd, errors.New("--wake takes no argument, --after, --skip or --timeout"))
				}
				lookup := lookupEnvFrom(cmd.Context())
				dir, _ := plugin.StateDir(f.stateDir, lookup)
				// No socket outside herdr, where a Claude runs this hook too.
				paths, _ := daemon.PathsFor(dir, plugin.EnvFrom(lookup).SocketPath)
				claude := report.ClaudeKey(lookup, report.SystemStat())
				return daemon.BoardWake(cmd.Context(), paths.Socket, claude, cmd.InOrStdin(), daemon.WakeRetry)
			}
			req := daemon.BoardWaitRequest{Timeout: timeout}
			if cmd.Flags().Changed("skip") {
				if cmd.Flags().Changed("after") {
					return badRequest(cmd, errors.New("--skip cannot be combined with --after"))
				}
				req.Skip = &skip
			}
			if cmd.Flags().Changed("after") {
				req.After = &after
			}
			return f.runOpThen(cmd, args, daemon.OpBoardWait, func() (any, error) { return req, nil }, func(socket string, data json.RawMessage) error {
				var res daemon.BoardStateResult
				if err := json.Unmarshal(data, &res); err != nil {
					return fmt.Errorf("read the daemon's answer: %w", err)
				}
				if res.TimedOut {
					return fmt.Errorf("%w: %s", ErrWaitTimedOut, timeout)
				}
				if req.Skip != nil {
					if res.Reader != store.ReaderBoss || len(res.Posts) == 0 || res.More == nil {
						return errors.New("invalid wait page, not marked seen")
					}
					return markPrinted(cmd, socket, daemon.BoardReadResult{Project: res.Project, Reader: res.Reader, Posts: res.Posts, More: *res.More, Mark: res.Mark, Newest: res.Newest}, res.Through)
				}
				return nil
			})
		},
	}
	f.add(c, false)
	c.Flags().Int64Var(&after, "after", 0, "answer once a post past this seq is on the board (default: your read mark)")
	c.Flags().DurationVar(&timeout, "timeout", daemon.DefaultBoardWait, "how long to wait, at most "+daemon.MaxBoardWait.String())
	c.Flags().BoolVar(&wake, "wake", false, "for a Claude Code hook: exit 2 when posts wait")
	c.Flags().StringSliceVar(&skip, "skip", nil, "boss only: skip ci_passed, approved or both and mark matching posts seen after printing")
	return c
}

// markPrinted moves the caller's mark through upto once cmd has printed page
// (A81): board.seen, naming whom the page was printed for, so that a caller
// now placed as another is refused. A page that is not posts after the mark,
// in order and up to upto, marks nothing.
func markPrinted(cmd *cobra.Command, socket string, page daemon.BoardReadResult, upto int64) error {
	prev := page.Mark
	for _, p := range page.Posts {
		if p.Seq <= prev || p.Seq > upto || p.ID == "" || p.Body == "" {
			return fmt.Errorf("invalid %s post, not marked seen", cmd.Name())
		}
		prev = p.Seq
	}
	req := daemon.BoardSeenRequest{Upto: upto}
	switch page.Reader {
	case store.ReaderBoss:
		req.BossProject = &page.Project
	case store.ReaderUser:
		req.UserProject = &page.Project
	}
	if page.Project == "" || (req.BossProject == nil && req.UserProject == nil) || upto > page.Newest || page.More < 0 {
		return fmt.Errorf("invalid %s page, not marked seen", cmd.Name())
	}
	if _, err := daemon.Workforce(cmd.Context(), socket, daemon.OpBoardSeen, req); err != nil {
		return fmt.Errorf("%s printed, seen status uncertain: %w", cmd.Name(), err)
	}
	return nil
}
