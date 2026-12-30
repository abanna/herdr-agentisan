package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/plugin"
)

func newInstallCmd() *cobra.Command {
	return &cobra.Command{Use: "install", Short: "Install or update the plugin in this herdr server", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		lookup := lookupEnvFrom(cmd.Context())
		action := plugin.EnvFrom(lookup).ActionID == cmd.Name()
		o, err := daemonOptions(cmd, "", !action)
		if err != nil {
			return err
		}
		if action {
			return daemon.Switch(cmd.Context(), o)
		}
		backup, err := daemon.Install(cmd.Context(), o, lookup)
		if err != nil {
			return fmt.Errorf("install (backup %s): %w", backup, err)
		}
		return printf(cmd.OutOrStdout(), "Installed %s (%s). Backup: %s\n", o.Version, o.Commit, backup)
	}}
}
