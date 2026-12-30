package install

import (
	"fmt"

	"github.com/jctanner/lax/internal/packagemanager"
	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
)

var sections = []repository.Kind{repository.Collections, repository.Roles}

func options(k *types.CmdKwargs) repository.Options {
	return repository.Options{Offline: k.Offline, Refresh: k.Refresh}
}

// Resolve both independent namespaces before touching the destination.
func resolve(client *repository.Client, roots requests) ([]packagemanager.Item, []lockedPackage, error) {
	var plan []packagemanager.Item
	var packages []lockedPackage
	for _, section := range sections {
		if len(roots[section]) == 0 {
			continue
		}
		catalog, err := client.Catalog(section)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", section, err)
		}
		specs, err := catalog.Resolve(roots[section])
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", section, err)
		}
		for _, s := range specs {
			digest, err := client.Digest(section, s)
			if err != nil {
				return nil, nil, err
			}
			name := s.Namespace + "." + s.Name
			for _, info := range catalog[name] {
				if info.Version == s.Version {
					packages = append(packages, lockedPackage{section, name, s.Version, digest, info.Dependencies})
					break
				}
			}
			plan = append(plan, packagemanager.Item{Kind: section, Spec: s})
		}
	}
	return plan, packages, nil
}

func Install(kind repository.Kind, k *types.CmdKwargs, args []string) error {
	roots, err := requirements(kind, k, args)
	if err != nil {
		return err
	}
	if k.Locked || k.Lockfile != "" {
		return syncLock(k, kind, roots, false)
	}
	server := k.Server
	if server == "" {
		server = "."
	}
	client, err := repository.OpenWithOptions(server, k.CacheDir, options(k))
	if err != nil {
		return err
	}
	plan, _, err := resolve(client, roots)
	if err != nil {
		return err
	}
	return packagemanager.Apply(k.DestDir, client, plan)
}
