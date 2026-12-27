// Package cli implements the smith command-line interface: a cobra root
// command of repo-level subcommands, with all target running behind the
// single `run` verb (see run.go for the grammar).
package cli

import (
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// Execute runs the root command and exits non-zero on failure.
func Execute(version string) {
	if err := newRootCmd(version).Execute(); err != nil {
		os.Exit(1)
	}
}

func newRootCmd(version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "smith",
		Short: "Smith — a language-agnostic monorepo build tool",
		Long: `Smith is a build tool for monorepos.

Repo-level commands work on the repository as a whole (init, new, fork,
sync, types, trust, doctor, tree, list, clean); "run" executes targets with a
closed word-count grammar — see "smith run --help". "tree", "list", and
"help" walk the repo level by level, and "tree <namespace> <project>
[--downstream]" shows a project's dependency graph in either direction;
"context" prints a scope's resolved environment.`,
		// Errors are self-descriptive (they list available targets or
		// suggest `smith sync`); a runtime failure is not a usage mistake,
		// so never dump the command tree after one.
		SilenceUsage: true,
		Version:      version,
	}
	root.PersistentFlags().Int("parallel", 1,
		"run N targets concurrently (default 1 = serial, live output)")
	root.PersistentFlags().BoolP("force", "f", false,
		"bypass the dirty cache: run every target even when its inputs are unchanged (successful runs still refresh the cache)")
	root.PersistentFlags().Bool("silent", false,
		"suppress the \"$ command\" echo of each step (headers, status lines, and step output are unaffected)")
	root.PersistentFlags().String("env", "",
		"select the environment: load dotenv/.<env>.env overlays and export SMITH_ENV to target steps (overrides $SMITH_ENV and repo.yml smith_env.default)")

	root.AddCommand(
		newInitCmd(),
		newNewCmd(),
		newForkCmd(),
		newSyncCmd(),
		newTypesCmd(),
		newTrustCmd(),
		newSmeltCmd(),
		newDoctorCmd(),
		newTreeCmd(),
		newListCmd(),
		newCleanCmd(),
		newRunCmd(),
		newHelpCmd(),
		newContextCmd(),
		newAgentsCmd(),
		newDocsCmd(),
	)
	return root
}

// stdout is where normal command output goes. cobra's own Print* helpers
// default to stderr (since v1.9); smith writes informational output to
// stdout so it can be piped or redirected.
func stdout(cmd *cobra.Command) io.Writer {
	return cmd.OutOrStdout()
}

// splitPassthrough separates the grammar args from the tokens after the
// first standalone "--". pflag consumes the "--" itself, packs the remaining
// tokens into Args(), and records the boundary at ArgsLenAtDash (-1 when no
// "--" was given).
func splitPassthrough(cmd *cobra.Command, args []string) (grammar, passthrough []string) {
	if n := cmd.ArgsLenAtDash(); n >= 0 {
		return args[:n], args[n:]
	}
	return args, nil
}

// passthroughSafe matches tokens that survive an sh -c re-parse unchanged
// without quoting: alphanumerics and a conservative safe-punctuation set.
var passthroughSafe = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)

// joinPassthrough renders passthrough tokens round-trip-safe for
// substitution into a step string and re-parsing by sh -c: a token is
// single-quoted iff it is empty or contains anything outside the safe
// charset (embedded single quotes close, escape, and reopen), and tokens
// are joined with single spaces. No tokens yields "".
func joinPassthrough(tokens []string) string {
	quoted := make([]string, len(tokens))
	for i, tok := range tokens {
		if tok == "" || !passthroughSafe.MatchString(tok) {
			quoted[i] = "'" + strings.ReplaceAll(tok, "'", `'\''`) + "'"
		} else {
			quoted[i] = tok
		}
	}
	return strings.Join(quoted, " ")
}
