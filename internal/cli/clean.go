package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/discovery"
)

func newCleanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "clean",
		Short: "Remove smith's dirty cache",
		Long: `Remove .smith/cache, the machine-local dirty cache of target closure
hashes. The next run re-executes everything and rebuilds the cache from
scratch. Only the cache is touched — installed types (.smith/types), the
lock, and project build outputs are left alone (cleaning outputs is the
job of a type's own clean target, where one exists).`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runClean(cmd)
		},
	}
}

func runClean(cmd *cobra.Command) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith clean: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	dir := filepath.Join(repoRoot, filepath.FromSlash(cache.DirName))
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stdout(cmd), "nothing to clean (%s does not exist)\n", cache.DirName)
		return nil
	} else if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("removing %s: %w", dir, err)
	}
	fmt.Fprintf(stdout(cmd), "removed %s\n", cache.DirName)
	return nil
}
