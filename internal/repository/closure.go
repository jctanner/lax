package repository

import (
	"fmt"
	"sort"

	"github.com/blang/semver/v4"
	"github.com/crillab/gophersat/solver"
)

type ClosureReport struct {
	Packages, Releases int
	Broken             []string
}

// CheckClosure pins one release at a time. Reuse the reachable clauses
// across versions, without carrying decisions between independent checks.
func (index Catalog) CheckClosure() ClosureReport {
	report := ClosureReport{Packages: len(index)}
	for name, infos := range index {
		report.Releases += len(infos)
		needsSolver := false
		for _, info := range infos {
			if _, err := semver.Parse(info.Version); err != nil {
				report.Broken = append(report.Broken, fmt.Sprintf("%s@%s: invalid semantic version", name, info.Version))
			} else if len(info.Dependencies) > 0 {
				needsSolver = true
			}
		}
		if !needsSolver {
			continue
		}
		p := index.compile([]string{name})
		for _, c := range p.packages[name] {
			if len(c.deps) == 0 {
				continue
			}
			reason := p.unavailable[c.id]
			if reason == "" {
				if solver.New(solver.ParseSlice(append(p.clauses, []int{c.id}))).Solve() == solver.Sat {
					continue
				}
				reason = "unsatisfiable transitive dependencies"
			}
			report.Broken = append(report.Broken, fmt.Sprintf("%s@%s: %s", name, c.info.Version, reason))
		}
	}
	sort.Strings(report.Broken)
	return report
}
