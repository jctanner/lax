package repository

import (
	"slices"
	"strings"
	"testing"

	"github.com/jctanner/lax/internal/utils"
)

func TestCollectionSAT(t *testing.T) {
	release := func(name, version string, deps ...string) CollectionManifest {
		info := CollectionInfo{Namespace: "acme", Name: name, Version: version, Dependencies: map[string]string{}}
		for i := 0; i < len(deps); i += 2 {
			info.Dependencies["acme."+deps[i]] = deps[i+1]
		}
		return CollectionManifest{CollectionInfo: info}
	}
	const one, two = "1.0.0", "2.0.0"
	catalog := []CollectionManifest{
		release("lib", one), release("lib", two), release("lib", "1.1.0-beta.1"),
		release("wide", one, "lib", ">=1.0.0"),
		release("narrow", one, "lib", "<1.1.0-beta.1"),
		release("high", one, "lib", ">=2.0.0"),
		release("diamond", one, "wide", "*", "narrow", "*"),
		release("conflict", one, "high", "*", "narrow", "*"),
		release("fallback", two, "missing", "*", "wide", "*"), release("fallback", one, "lib", "*"),
		release("cycle", one, "other", "*"), release("other", one, "cycle", "*"),
		release("branch", two, "lib", two), release("branch", one, "lib", one),
		release("backtrack", one, "branch", "*", "narrow", "*"),
		release("bad", one, "lib", "garbage"),
	}
	for _, tc := range []struct {
		name, constraint string
		want             []string
	}{
		{"diamond", "", []string{"diamond@1.0.0", "narrow@1.0.0", "wide@1.0.0", "lib@1.0.0"}},
		{"conflict", "", nil}, {"absent", "", nil}, {"bad", "", nil}, {"lib", "wat", nil},
		{"fallback", "", []string{"fallback@1.0.0", "lib@2.0.0"}},
		{"fallback", two, nil},
		{"cycle", "", []string{"cycle@1.0.0", "other@1.0.0"}},
		{"lib", ">=1.0.0, <2.0.0, !=1.1.0-beta.1", []string{"lib@1.0.0"}},
		{"lib", "==1.1.0-beta.1", []string{"lib@1.1.0-beta.1"}},
		{"backtrack", "", []string{"backtrack@1.0.0", "branch@1.0.0", "narrow@1.0.0", "lib@1.0.0"}},
	} {
		t.Run(tc.name+tc.constraint, func(t *testing.T) {
			for range 2 {
				slices.Reverse(catalog)
				plan, err := newCatalog(catalog).Resolve([]utils.InstallSpec{{Namespace: "acme", Name: tc.name, Version: tc.constraint}})
				var got []string
				for _, s := range plan {
					got = append(got, s.Name+"@"+s.Version)
				}
				if (err != nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
					t.Fatalf("got %v, error %v, want %v", got, err, tc.want)
				}
			}
		})
	}
}

func TestJointResolutionAndClosure(t *testing.T) {
	root := func(name, version string) utils.InstallSpec {
		return utils.InstallSpec{Namespace: "acme", Name: name, Version: version}
	}
	const one, two = "1.0.0", "2.0.0"
	catalog := newCatalog([]CollectionManifest{
		{CollectionInfo{"acme", "lib", one, nil}},
		{CollectionInfo{"acme", "lib", two, nil}},
		{CollectionInfo{"acme", "app", one, map[string]string{"acme.lib": one}}},
		{CollectionInfo{"acme", "app", two, map[string]string{"acme.lib": two}}},
		{CollectionInfo{"acme", "old", one, map[string]string{"acme.lib": one}}},
		{CollectionInfo{"acme", "bad", one, nil}},
		{CollectionInfo{"acme", "bad", two, map[string]string{"acme.absent": "*"}}},
		{CollectionInfo{"acme", "conflict", one, map[string]string{"acme.app": two, "acme.old": "*"}}},
	})
	plan, err := catalog.Resolve([]utils.InstallSpec{root("app", ""), root("old", ""), root("lib", ">=1.0.0"), root("lib", "<2.0.0")})
	if err != nil || len(plan) != 3 || plan[0].Version != one || plan[2].Version != one {
		t.Fatalf("%+v %v", plan, err)
	}
	for _, roots := range [][]utils.InstallSpec{{root("app", two), root("old", "")}, {root("lib", one), root("lib", two)}} {
		if plan, err := catalog.Resolve(roots); err == nil || plan != nil {
			t.Fatalf("expected conflict, got %+v", plan)
		}
	}
	report := catalog.CheckClosure()
	if report.Packages != 5 || report.Releases != 8 || len(report.Broken) != 2 || !strings.Contains(report.Broken[0], "acme.bad@2.0.0") || !strings.Contains(report.Broken[1], "acme.conflict@1.0.0") {
		t.Fatalf("%+v", report)
	}
}
