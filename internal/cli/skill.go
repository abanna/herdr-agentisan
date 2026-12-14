package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/abanna/herdr-agentisan/internal/skillinstall"
)

// newSkillCmd is skill: the skills the plugin ships (#219).
func newSkillCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "skill",
		Short: "Install the skills the plugin ships",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("%s needs a subcommand; see --help", cmd.CommandPath())
		},
	}
	var projectDir string
	install := &cobra.Command{
		Use:   "install",
		Short: "Install the herdr-workforce skill into <project>/.claude/skills, refusing an existing or bundle-owned one",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := skillinstall.Install(projectDir)
			if err != nil {
				return fmt.Errorf("skill install: %w", err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), dir)
			return err //nolint:wrapcheck // trivial write
		},
	}
	install.Flags().StringVar(&projectDir, "project-dir", "", "the project to install into (required)")
	_ = install.MarkFlagRequired("project-dir")
	c.AddCommand(install)
	return c
}
