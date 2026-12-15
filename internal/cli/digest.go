package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// newTeamDigestCmd is team digest (#267): the snapshot op's answer, which
// the daemon serves from its cache, as dashboard.Digest's block, asked and
// refused as the workforce commands are (runOpThen).
func newTeamDigestCmd() *cobra.Command {
	var f opFlags
	var project string
	var asJSON bool
	c := &cobra.Command{
		Use:   "digest",
		Short: "The team's open PRs, seats and test slots as one block, from the daemon's snapshot",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !asJSON {
				f.render = renderDigest
			}
			return f.runOp(cmd, args, "snapshot", func() (any, error) {
				sel := daemon.Selector{Project: project}
				if project == "" {
					sel.WorkspaceID, _ = lookupEnvFrom(cmd.Context())("HERDR_WORKSPACE_ID")
				}
				return sel, nil
			})
		},
	}
	f.add(c, false)
	c.Flags().StringVar(&project, "project", "", "the team's project (default: the team of HERDR_WORKSPACE_ID)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the snapshot op's answer")
	return c
}

// renderDigest is the snapshot op's data as the digest, decoded strictly.
func renderDigest(data json.RawMessage) (string, error) {
	s, err := snapshot.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("%w: snapshot: %w", daemon.ErrProtocol, err)
	}
	return dashboard.Digest(s, time.Now()), nil
}
