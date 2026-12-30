package install

import (
	"strings"
	"testing"

	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
)

func TestRequirements(t *testing.T) {
	both, err := readRequirements(strings.NewReader(`
roles: [acme.role]
collections:
  - acme.app
  - name: acme.lib
    type: galaxy
    version: ">=1.0.0,<2.0.0"
  - acme.lib:!=1.2.3
`), "")
	roots := both[repository.Collections]
	if len(both[repository.Roles]) != 1 {
		t.Fatalf("%v %v", both, err)
	}
	if err != nil || len(roots) != 3 || roots[0].Name != "app" || roots[1].Version != ">=1.0.0,<2.0.0" || roots[2].Version != "!=1.2.3" {
		t.Fatalf("%+v %v", roots, err)
	}
	for _, input := range []string{"collections: []", "collections: [bad]", "collections: [{name: a.b, type: git}]", "collections: [{name: a.b, source: other}]", "collections: [{name: a.b, verison: 1}]", "collections: [a.b]\n---\ncollections: [c.d]"} {
		if _, err := readRequirements(strings.NewReader(input), repository.Collections); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	args := []string{"acme.app", "acme.lib:<2.0.0"}
	reqs, err := requirements(repository.Collections, &types.CmdKwargs{}, args)
	specs := reqs[repository.Collections]
	if err != nil || len(specs) != 2 || specs[1].Version != "<2.0.0" {
		t.Fatalf("%+v %v", specs, err)
	}
	if _, err := requirements(repository.Collections, &types.CmdKwargs{Version: "1.0.0"}, args); err == nil {
		t.Fatal("accepted ambiguous version")
	}
}
