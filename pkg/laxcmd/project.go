package laxcmd

import (
	"fmt"

	"github.com/jctanner/lax/internal/install"
	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
	"github.com/spf13/cobra"
)

func cacheFlags(cmd *cobra.Command, k *types.CmdKwargs, cache string) {
	f := cmd.Flags()
	f.StringVar(&k.CacheDir, "cachedir", cache, "cache directory")
	f.BoolVar(&k.Offline, "offline", false, "use local files and the existing cache only")
	f.BoolVar(&k.Refresh, "refresh", false, "download fresh metadata and artifacts")
	cmd.MarkFlagsMutuallyExclusive("offline", "refresh")
}

func lockFlags(cmd *cobra.Command, k *types.CmdKwargs) {
	cmd.Flags().StringVar(&k.Lockfile, "lockfile", "", "lock path (default lax.lock beside the requirements file)")
	cmd.Flags().BoolVar(&k.Locked, "locked", false, "require a lock matching the requested roots")
}

func projectCommands(root *cobra.Command, cache, dest string) {
	cacheCmd := &cobra.Command{Use: "cache", Short: "Manage repository caches"}
	for _, op := range []struct{ name, help string }{
		{"info", "Report disk usage"},
		{"verify", "Verify cached files against the index or a lockfile"},
		{"prune", "Remove archives absent from the cached index"},
		{"clean", "Remove cached metadata and archives for one server"},
	} {
		var server, dir, lock string
		cmd := &cobra.Command{
			Use: op.name, Args: cobra.NoArgs, Short: op.help,
			RunE: func(cmd *cobra.Command, args []string) error {
				if lock != "" {
					k := types.CmdKwargs{Server: server, CacheDir: dir, Lockfile: lock, Offline: true}
					if err := install.Sync(&k, true); err != nil {
						return err
					}
					fmt.Fprintln(cmd.OutOrStdout(), "All locked artifacts verified")
					return nil
				}
				return repository.ManageCache(server, dir, op.name, cmd.OutOrStdout())
			},
		}
		cmd.Flags().StringVar(&server, "server", "", "repository URL")
		cmd.Flags().StringVar(&dir, "cachedir", cache, "cache directory")
		if op.name == "verify" {
			cmd.Flags().StringVar(&lock, "lockfile", "", "verify every pinned artifact offline")
			cmd.MarkFlagsOneRequired("server", "lockfile")
		} else {
			cmd.MarkFlagRequired("server")
		}
		cacheCmd.AddCommand(cmd)
	}
	root.AddCommand(cacheCmd)
	for _, action := range []string{"lock", "sync", "warm"} {
		k := &types.CmdKwargs{}
		cmd := &cobra.Command{Use: action, Args: cobra.NoArgs, SilenceUsage: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				if action == "lock" {
					return install.Lock(k)
				}
				return install.Sync(k, action == "warm")
			}}
		cacheFlags(cmd, k, cache)
		f := cmd.Flags()
		f.StringVar(&k.Server, "server", "", "repository directory or URL (defaults to lock source or current directory)")
		if action == "lock" {
			cmd.Short = "Resolve requirements into a reproducible lockfile"
			f.StringVarP(&k.RequirementsFile, "requirements-file", "r", "requirements.yml", "requirements file")
			f.StringVar(&k.Lockfile, "lockfile", "", "output path (default lax.lock beside requirements)")
			f.BoolVar(&k.Prefetch, "prefetch", false, "fetch and verify all pinned artifacts")
		} else {
			lockFlags(cmd, k)
			f.StringVarP(&k.RequirementsFile, "requirements-file", "r", "", "check the lock against this requirements file")
			if action == "sync" {
				cmd.Short = "Install exact releases from lax.lock"
				f.StringVar(&k.DestDir, "dest", dest, "installation directory")
			} else {
				cmd.Short = "Fetch and verify locked archives without installing them"
			}
		}
		if action == "warm" {
			cacheCmd.AddCommand(cmd)
		} else {
			root.AddCommand(cmd)
		}
	}
}
