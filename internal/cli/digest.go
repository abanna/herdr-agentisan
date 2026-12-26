package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/bossshift"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/plugin"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// newTeamDigestCmd is team digest (#267): the snapshot op's answer, which
// the daemon serves from its cache, as dashboard.Digest's block, asked and
// refused as the workforce commands are (runOpThen).
func newTeamDigestCmd() *cobra.Command {
	var f opFlags
	var project, attempt string
	var asJSON bool
	var board bool
	c := &cobra.Command{
		Use:   "digest",
		Short: "The team's open PRs, seats and test slots as one block, from the daemon's snapshot",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("read-in") && (project == "" || attempt == "" || asJSON) {
				return badRequest(cmd, errors.New("--read-in needs an attempt and --project, without --json"))
			}
			if board && (cmd.Flags().Changed("project") || asJSON) {
				return badRequest(cmd, errors.New("--board cannot be combined with --project, --read-in or --json"))
			}
			var page daemon.BoardReadResult
			if board {
				const limit = 10
				// Hold the preview until the snapshot succeeds so either refusal stands alone.
				peek := f
				peek.render = func(data json.RawMessage) (string, error) {
					if err := json.Unmarshal(data, &page); err != nil {
						return "", fmt.Errorf("%w: board.peek: %w", daemon.ErrProtocol, err)
					}
					if page.Project == "" || page.After == nil || *page.After != page.Mark || len(page.Posts) > limit {
						return "", fmt.Errorf("%w: invalid board.peek page", daemon.ErrProtocol)
					}
					return "", nil
				}
				if err := peek.runOp(cmd, args, daemon.OpBoardPeek, func() (any, error) {
					return daemon.BoardPeekRequest{Limit: limit}, nil
				}); err != nil {
					return err
				}
			}
			if !asJSON {
				f.render = func(data json.RawMessage) (string, error) {
					block, err := renderDigest(cmd, data, project, attempt)
					if err != nil || page.Project == "" {
						return block, err
					}
					return dashboard.DigestBoard(page) + block, nil
				}
			}
			return f.runOp(cmd, args, "snapshot", func() (any, error) {
				if page.Project != "" {
					return daemon.Selector{Project: page.Project}, nil
				}
				sel := daemon.Selector{Project: project}
				if project == "" {
					sel.WorkspaceID, _ = lookupEnvFrom(cmd.Context())("HERDR_WORKSPACE_ID")
				}
				return sel, nil
			})
		},
	}
	f.add(c, false)
	c.Flags().StringVar(&attempt, "read-in", "", "include configured rules and handoff for this shift attempt (requires --project)")
	c.Flags().StringVar(&project, "project", "", "the team's project (default: the team of HERDR_WORKSPACE_ID)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the snapshot op's answer")
	c.Flags().BoolVar(&board, "board", false, "preview up to ten unread posts without moving your mark (no --project, --read-in or --json)")
	return c
}

// renderDigest is the snapshot op's data as the digest, decoded strictly.
func renderDigest(cmd *cobra.Command, data json.RawMessage, project, attempt string) (string, error) {
	s, err := snapshot.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("%w: snapshot: %w", daemon.ErrProtocol, err)
	}
	if attempt == "" {
		return dashboard.Digest(s, time.Now()), nil
	}
	dir := plugin.ConfigDir(lookupEnvFrom(cmd.Context()))
	rules, progress, err := settings.ReadInPaths(dir, project)
	if err != nil {
		return "", fmt.Errorf("read-in configuration: %w", err)
	}
	r := bossshift.ReadIn{Project: project, Attempt: attempt, Rules: rules, Progress: progress}
	r.Short, r.ShortLimit = dashboard.ShortReadInDigest(s)
	text, err := r.Format(s.Team, dashboard.ReadInDigest(s, time.Now()))
	if err != nil {
		return "", fmt.Errorf("read-in: %w", err)
	}
	return text, nil
}
