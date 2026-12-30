package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/blang/semver/v4"
	"github.com/jctanner/lax/internal/packagemanager"
	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
	"github.com/jctanner/lax/internal/utils"
)

type lockedPackage struct {
	Kind         repository.Kind   `json:"kind"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	SHA256       string            `json:"sha256"`
	Dependencies map[string]string `json:"dependencies,omitempty"`
}

type lockFile struct {
	Format   int                          `json:"format"`
	Server   string                       `json:"server"`
	Roots    map[repository.Kind][]string `json:"requirements"`
	Packages []lockedPackage              `json:"packages"`
}

func lockPath(k *types.CmdKwargs) string {
	if k.Lockfile != "" {
		return k.Lockfile
	}
	return filepath.Join(filepath.Dir(k.RequirementsFile), "lax.lock")
}

func encodeRoots(roots requests) map[repository.Kind][]string {
	result := map[repository.Kind][]string{}
	for kind, specs := range roots {
		for _, s := range specs {
			name := s.Namespace + "." + s.Name
			if s.Version != "" {
				name += ":" + s.Version
			}
			result[kind] = append(result[kind], name)
		}
	}
	return result
}

func Lock(k *types.CmdKwargs) error {
	roots, err := requirements("", k, nil)
	if err != nil {
		return err
	}
	target := lockPath(k)
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	req, err := filepath.Abs(k.RequirementsFile)
	if err != nil {
		return err
	}
	if abs == req {
		return fmt.Errorf("lockfile cannot replace the requirements file")
	}
	server := k.Server
	if server == "" {
		server = "."
	}
	client, err := repository.OpenWithOptions(server, k.CacheDir, options(k))
	if err != nil {
		return err
	}
	plan, packages, err := resolve(client, roots)
	if err != nil {
		return err
	}
	if utils.IsURL(server) {
		server = strings.TrimRight(server, "/")
	} else {
		base, err := filepath.Abs(server)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(filepath.Dir(abs), base)
		if err != nil {
			return err
		}
		server = filepath.ToSlash(relative)
	}
	if k.Prefetch {
		if err := warm(client, plan); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(lockFile{1, server, encodeRoots(roots), packages}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(abs), ".lax-lock-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), abs); err != nil {
		return err
	}
	fmt.Printf("Locked %d packages in %s\n", len(packages), target)
	return nil
}

func warm(client *repository.Client, plan []packagemanager.Item) error {
	for _, p := range plan {
		if err := client.Prefetch(p.Kind, p.Spec); err != nil {
			return err
		}
	}
	return nil
}

func Sync(k *types.CmdKwargs, cacheOnly bool) error {
	var roots requests
	if k.RequirementsFile != "" || k.Locked {
		if k.RequirementsFile == "" {
			k.RequirementsFile = filepath.Join(filepath.Dir(lockPath(k)), "requirements.yml")
		}
		var err error
		roots, err = requirements("", k, nil)
		if err != nil {
			return err
		}
	}
	return syncLock(k, "", roots, cacheOnly)
}

// Validate the pinned graph independently of current repository metadata.
// A role and a collection may share the same name, even at different versions.
func (l lockFile) validate() (requests, []packagemanager.Item, map[string]string, error) {
	if l.Format != 1 || l.Server == "" || len(l.Roots) == 0 || len(l.Packages) == 0 {
		return nil, nil, nil, fmt.Errorf("invalid or unsupported lockfile")
	}
	catalogs := map[repository.Kind]repository.Catalog{repository.Collections: {}, repository.Roles: {}}
	roots := requests{}
	for kind, names := range l.Roots {
		if catalogs[kind] == nil || len(names) == 0 {
			return nil, nil, nil, fmt.Errorf("invalid lockfile requirements section %q", kind)
		}
		for _, name := range names {
			s, err := requirement(kind, name, "")
			if err != nil {
				return nil, nil, nil, err
			}
			roots[kind] = append(roots[kind], s)
		}
	}
	digests := map[string]string{}
	for _, p := range l.Packages {
		catalog := catalogs[p.Kind]
		if catalog == nil || len(catalog[p.Name]) != 0 {
			return nil, nil, nil, fmt.Errorf("unknown kind or duplicate locked package %s", p.Name)
		}
		s, err := requirement(p.Kind, p.Name, p.Version)
		if err != nil {
			return nil, nil, nil, err
		}
		if _, err := semver.Parse(p.Version); err != nil {
			return nil, nil, nil, fmt.Errorf("invalid locked version for %s", p.Name)
		}
		catalog[p.Name] = []repository.CollectionInfo{{Namespace: s.Namespace, Name: s.Name, Version: p.Version, Dependencies: p.Dependencies}}
		digests[repository.ArtifactKey(p.Kind, s)] = p.SHA256
	}
	var plan []packagemanager.Item
	for _, kind := range sections {
		if len(roots[kind]) == 0 {
			continue
		}
		specs, err := catalogs[kind].Resolve(roots[kind])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("inconsistent lockfile: %w", err)
		}
		for _, s := range specs {
			plan = append(plan, packagemanager.Item{Kind: kind, Spec: s})
		}
	}
	if len(plan) != len(l.Packages) {
		return nil, nil, nil, fmt.Errorf("unreachable packages in lockfile")
	}
	return roots, plan, digests, nil
}

func syncLock(k *types.CmdKwargs, kind repository.Kind, expected requests, cacheOnly bool) error {
	path := lockPath(k)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l lockFile
	if err := dec.Decode(&l); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing data in lockfile")
	}
	roots, plan, digests, err := l.validate()
	if err != nil {
		return err
	}
	if kind != "" {
		roots = requests{kind: roots[kind]}
		var selected []packagemanager.Item
		for _, p := range plan {
			if p.Kind == kind {
				selected = append(selected, p)
			}
		}
		plan = selected
	}
	if expected != nil && !reflect.DeepEqual(expected, roots) {
		return fmt.Errorf("requirements differ from %s; run lax lock", path)
	}
	server := l.Server
	if !utils.IsURL(server) {
		server = filepath.Join(filepath.Dir(path), filepath.FromSlash(server))
	}
	if k.Server != "" {
		server = k.Server
	}
	client, err := repository.Pinned(server, k.CacheDir, options(k), digests)
	if err != nil {
		return err
	}
	for _, p := range plan {
		if _, err := client.Digest(p.Kind, p.Spec); err != nil {
			return err
		}
	}
	if cacheOnly {
		return warm(client, plan)
	}
	return packagemanager.Apply(k.DestDir, client, plan)
}
