package repository

import (
	"fmt"
	"sort"
	"strings"

	"github.com/blang/semver/v4"
	"github.com/crillab/gophersat/solver"
	"github.com/jctanner/lax/internal/types"
	"github.com/jctanner/lax/internal/utils"
)

func readCatalog(path string) (Catalog, error) {
	manifests, err := ExtractCollectionManifestsFromTarGz(path)
	if err != nil {
		return nil, fmt.Errorf("read collection metadata: %w", err)
	}
	return newCatalog(manifests), nil
}

type candidate struct {
	info    CollectionInfo
	version semver.Version
	id      int
	deps    []string
}

func matchingVersions(versions []*candidate, constraint string) ([]int, error) {
	constraint = strings.TrimSpace(constraint)
	var matches []int
	var check semver.Range
	if constraint != "" && constraint != "*" {
		for _, part := range strings.Split(constraint, ",") {
			if strings.TrimSpace(part) == "" {
				return nil, fmt.Errorf("invalid constraint %q", constraint)
			}
		}
		var err error
		check, err = semver.ParseRange(strings.ReplaceAll(constraint, ",", " "))
		if err != nil {
			return nil, fmt.Errorf("invalid constraint %q: %w", constraint, err)
		}
	}
	for _, v := range versions {
		if check == nil || check(v.version) {
			matches = append(matches, v.id)
		}
	}
	return matches, nil
}

type Catalog map[string][]CollectionInfo

func newCatalog(manifests []CollectionManifest) Catalog {
	index := Catalog{}
	for _, m := range manifests {
		c := m.CollectionInfo
		key := c.Namespace + "." + c.Name
		index[key] = append(index[key], c)
	}
	return index
}

type problem struct {
	packages    map[string][]*candidate
	clauses     [][]int
	unavailable map[int]string
}

func (index Catalog) compile(names []string) problem {
	// Number only packages reachable through some candidate. Each release
	// gets a SAT variable. Dependency order also defines the preference order.
	packages := map[string][]*candidate{}
	queue := append([]string(nil), names...)
	next := 1
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		if _, ok := packages[name]; ok {
			continue
		}
		var versions []*candidate
		for _, info := range index[name] {
			v, err := semver.Parse(info.Version)
			if err != nil {
				continue
			}
			c := &candidate{info: info, version: v, id: next}
			next++
			for dep := range info.Dependencies {
				c.deps = append(c.deps, dep)
			}
			sort.Strings(c.deps)
			queue = append(queue, c.deps...)
			versions = append(versions, c)
		}
		sort.Slice(versions, func(i, j int) bool {
			a, b := versions[i], versions[j]
			if a.version.EQ(b.version) {
				return a.info.Version > b.info.Version
			}
			return a.version.GT(b.version)
		})
		packages[name] = versions
	}

	var clauses [][]int
	unavailable := map[int]string{}
	for name, versions := range packages {
		// A prefix flag records whether an earlier release was selected.
		// This enforces at most one release in linear space.
		previous := 0
		for i, c := range versions {
			if previous != 0 {
				clauses = append(clauses, []int{-previous, -c.id})
			}
			if i+1 < len(versions) {
				clauses = append(clauses, []int{-c.id, next})
				if previous != 0 {
					clauses = append(clauses, []int{-previous, next})
				}
				previous = next
				next++
			}
			for _, dep := range c.deps {
				constraint := c.info.Dependencies[dep]
				ids, err := matchingVersions(packages[dep], constraint)
				if (err != nil || len(ids) == 0) && unavailable[c.id] == "" {
					detail := fmt.Sprintf("%s %s requires %s %q", name, c.info.Version, dep, constraint)
					if err != nil {
						detail += ": " + err.Error()
					}
					unavailable[c.id] = detail
				}
				// Selecting this release implies at least one matching dependency.
				// No matches makes just this release unavailable.
				clauses = append(clauses, append([]int{-c.id}, ids...))
			}
		}
	}

	return problem{packages, clauses, unavailable}
}

func (index Catalog) Resolve(specs []utils.InstallSpec) ([]utils.InstallSpec, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("no packages requested")
	}
	var names, requests []string
	for _, spec := range specs {
		name := spec.Namespace + "." + spec.Name
		names = append(names, name)
		requests = append(requests, strings.TrimSpace(name+" "+spec.Version))
	}
	p := index.compile(names)
	clauses := p.clauses
	for i, spec := range specs {
		ids, err := matchingVersions(p.packages[names[i]], spec.Version)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", names[i], err)
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("no release matches %s", requests[i])
		}
		if len(ids) == 1 && p.unavailable[ids[0]] != "" {
			return nil, fmt.Errorf("cannot resolve %s: %s", requests[i], p.unavailable[ids[0]])
		}
		clauses = append(clauses, ids)
	}
	// Prefer the newest globally feasible root, then dependencies breadth
	// first. Only walk selected releases so optional SAT assignments stay out.
	queue := names
	selected := map[string]bool{}
	var plan []utils.InstallSpec
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		if selected[name] {
			continue
		}
		versions := p.packages[name]
		idx := sort.Search(len(versions), func(n int) bool {
			prefix := make([]int, n+1)
			for j, c := range versions[:n+1] {
				prefix[j] = c.id
			}
			return solver.New(solver.ParseSlice(append(clauses, prefix))).Solve() == solver.Sat
		})
		if idx == len(versions) {
			return nil, fmt.Errorf("conflicting requirements: %s", strings.Join(requests, ", "))
		}
		c := versions[idx]
		clauses = append(clauses, []int{c.id})
		selected[name] = true
		queue = append(queue, c.deps...)
		plan = append(plan, utils.InstallSpec{Namespace: c.info.Namespace, Name: c.info.Name, Version: c.info.Version})
	}
	return plan, nil
}

// Role and collection names occupy independent catalogs. Older repositories
// may have dependencies under GalaxyInfo instead of at the document root.
func roleCatalog(manifests []types.RoleMeta) Catalog {
	index := Catalog{}
	for _, m := range manifests {
		g := m.GalaxyInfo
		deps := map[string]string{}
		for _, list := range [][]types.RoleDependency{m.Dependencies, g.Dependencies} {
			for _, d := range list {
				name := d.Name
				if name == "" {
					name = d.Src
				}
				version := strings.TrimSpace(d.Version)
				if old, ok := deps[name]; ok && old != "" && old != "*" {
					if version == "" || version == "*" {
						continue
					}
					version = old + "," + version
				}
				deps[name] = version
			}
		}
		name := g.Namespace + "." + g.RoleName
		index[name] = append(index[name], CollectionInfo{Namespace: g.Namespace, Name: g.RoleName, Version: g.Version, Dependencies: deps})
	}
	return index
}
