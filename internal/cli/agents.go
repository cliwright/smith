package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith"
)

func newAgentsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "agents",
		Short: "Print the agent guide (model, trust, non-interactive usage)",
		Long: `Print the agent onboarding guide embedded in this binary: what
Smith is, its trust model, how to scaffold and run without a TTY, how
caching and --parallel behave, and where to find version-matched docs.

The guide is deliberately short and stable. Use "smith <command> --help"
for exact flags and "smith docs" for full documentation pages.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(stdout(cmd), smith.AgentGuide())
			return err
		},
	}
}
