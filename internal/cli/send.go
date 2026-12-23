package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// newSendCmd is send (ADR-001 D8, A30): it asks the daemon to queue a
// message, which the daemon types into the recipient's agent exactly once.
// Like the workforce commands, stdout is exactly one JSON object on every
// path, and it exits 1 when refused.
func newSendCmd() *cobra.Command {
	var f opFlags
	var files []string
	var id string
	c := &cobra.Command{
		Use:   "send <to> <body|->",
		Short: "Queue a message for a worker or a boss (boss: your own team's)",
		Long: "Queues the body for the recipient, which the daemon types into its agent\n" +
			"once: a worker by logical id, a team's boss by name (<short>-boss), or boss\n" +
			"for your own team's. A body of - is read from stdin. See docs/messaging.md.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(files) != 0 {
				if len(files) != 1 || files[0] == "" || len(args) != 1 || args[0] == "" {
					return badRequest(cmd, errors.New("pass one recipient and one --file <path> without a body"))
				}
				ref, err := workforce.FileReference(files[0])
				if err != nil {
					return badRequest(cmd, err)
				}
				args = []string{args[0], ref}
			}
			if len(args) != 2 {
				return badRequest(cmd, fmt.Errorf("%s takes a recipient and a body, got %d arguments: quote the body, or pass - and write it to stdin", cmd.CommandPath(), len(args)))
			}
			if cmd.Flags().Changed("message-id") && !store.ValidMessageID(id) {
				return badRequest(cmd, errors.New("invalid message ID"))
			}
			body := args[1]
			if body == "-" {
				read, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), store.MaxBody+1))
				if err != nil {
					return badRequest(cmd, fmt.Errorf("read the body from stdin: %w", err))
				}
				if len(read) > store.MaxBody {
					return refuseWith(cmd, "too_large", fmt.Sprintf("the body on stdin is over %d bytes", store.MaxBody)+workforce.FileHint)
				}
				body = string(read)
			}
			// Before the request's encoding would replace each byte that is
			// not UTF-8, and grow the body by two bytes for it.
			if err := store.CheckBody(body); err != nil {
				if errors.Is(err, store.ErrTooLarge) {
					return refuseWith(cmd, "too_large", err.Error()+workforce.FileHint)
				}
				return badRequest(cmd, err)
			}
			return f.runOp(cmd, nil, daemon.OpSend, func() (any, error) {
				ctx := cmd.Context()
				lookup := lookupEnvFrom(ctx)
				pane := report.PaneFrom(lookup)
				pane.Lineage = lineageFrom(ctx)()
				caller, err := workforce.FindCaller(ctx, herdr.Client{SocketPath: pane.SocketPath}, pane, lookup)
				return workforce.SendRequest{MessageID: id, To: args[0], Body: body, CallerPane: caller.Pane, Worker: caller.Worker}, err //nolint:wrapcheck // workforce wraps it
			})
		},
	}
	c.Example = "  herdr-agentisan send <to> --file <path>"
	c.Flags().StringVar(&id, "message-id", "", "fresh ULID saved before this send (message new-id)")
	f.add(c, false)
	c.Flags().StringArrayVar(&files, "file", nil, "send a shared file's absolute path, byte count and SHA-256")
	c.SetFlagErrorFunc(badRequest)
	return c
}

func newMessageCmd() *cobra.Command {
	mint := &cobra.Command{Use: "new-id", Short: "Generate a fresh local message ID", Args: cobra.ArbitraryArgs}
	mint.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) != 0 {
			return badRequest(cmd, errors.New("new-id takes no arguments"))
		}
		id, err := store.NewMessageID()
		if err != nil {
			return refuseWith(cmd, "failed", err.Error())
		}
		data, err := json.Marshal(map[string]string{"id": id})
		if err != nil {
			return refuseWith(cmd, "failed", err.Error())
		}
		return printEnvelope(cmd.OutOrStdout(), envelope{OK: true, Data: data})
	}
	mint.SetFlagErrorFunc(badRequest)
	var f opFlags
	status := &cobra.Command{Use: "status <id>", Short: "Read a sent message's current state", Args: cobra.ArbitraryArgs}
	status.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 || !store.ValidMessageID(args[0]) {
			return badRequest(cmd, errors.New("status takes one message ULID"))
		}
		return f.runOp(cmd, nil, daemon.OpMessageStatus, func() (any, error) {
			_, err := callerPane(cmd)
			return map[string]string{"id": args[0]}, err
		})
	}
	f.add(status, false)
	status.SetFlagErrorFunc(badRequest)
	return workforceGroup("message", "Allocate an ID or inspect a sent message", mint, status)
}
