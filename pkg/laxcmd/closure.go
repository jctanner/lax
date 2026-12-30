package laxcmd

import (
	"fmt"

	"github.com/jctanner/lax/internal/repository"
	"github.com/spf13/cobra"
)

func closureCommand(defaultCache string) *cobra.Command {
	var server, cache string
	var roles, collections bool
	var opts repository.Options
	cmd := &cobra.Command{
		Use:          "repoclosure",
		Short:        "Check role and collection releases for satisfiable dependencies",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := repository.OpenWithOptions(server, cache, opts)
			if err != nil {
				return err
			}
			broken := 0
			for _, kind := range []repository.Kind{repository.Collections, repository.Roles} {
				if roles && kind != repository.Roles || collections && kind != repository.Collections {
					continue
				}
				catalog, err := client.Catalog(kind)
				if err != nil {
					return fmt.Errorf("%s: %w", kind, err)
				}
				report := catalog.CheckClosure()
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "%s\nPackages: %d\nReleases: %d\nInstallable: %d\nBroken: %d\n", kind, len(catalog), report.Releases, report.Releases-len(report.Broken), len(report.Broken))
				for _, line := range report.Broken {
					fmt.Fprintln(out, line)
				}
				broken += len(report.Broken)
			}
			if broken > 0 {
				return fmt.Errorf("repository has %d broken releases", broken)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", ".", "repository directory or URL")
	cmd.Flags().StringVar(&cache, "cachedir", defaultCache, "metadata cache directory")
	cmd.Flags().BoolVar(&roles, "roles", false, "check only standalone roles")
	cmd.Flags().BoolVar(&collections, "collections", false, "check only collections")
	cmd.MarkFlagsMutuallyExclusive("roles", "collections")
	cmd.Flags().BoolVar(&opts.Offline, "offline", false, "use only local or cached metadata")
	cmd.Flags().BoolVar(&opts.Refresh, "refresh", false, "download fresh metadata")
	cmd.MarkFlagsMutuallyExclusive("offline", "refresh")
	return cmd
}
