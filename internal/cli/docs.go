package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith"
)

func newDocsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "docs [page]",
		Short: "Print embedded documentation pages (matches this binary version)",
		Long: `Print Smith's documentation embedded in this binary as raw markdown.

With no arguments, lists the available page names. With one page name
(the .md suffix is optional), prints that page. These pages always match
the version of the smith binary you are running, with no network access.
ADRs are on the web site (see "smith agents" for pointers).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := stdout(cmd)
			if len(args) == 0 {
				fmt.Fprintln(out, "available pages:")
				for _, page := range smith.DocPages() {
					fmt.Fprintf(out, "  %s\n", page)
				}
				return nil
			}
			doc, err := smith.Doc(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(out, doc)
			return err
		},
	}
}
