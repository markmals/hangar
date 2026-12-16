package registry

import (
	"slices"
	"testing"
)

func TestEveryMutatingCommandButServiceRunHasDryRunAndViceVersa(t *testing.T) {
	for _, c := range Commands() {
		_, hasFlag := c.Flag("dry-run")
		wantDryRun := c.Mutates && c.ID != "service.run"
		if hasFlag != wantDryRun {
			t.Errorf("%s: --dry-run flag present = %v, want %v", c.ID, hasFlag, wantDryRun)
		}
		if (c.DryRun != "") != wantDryRun {
			t.Errorf("%s: DryRun text present = %v, want %v", c.ID, c.DryRun != "", wantDryRun)
		}
	}
}

func TestLocalSchemaNamesDoNotCollideWithOpenAPIComponents(t *testing.T) {
	set := schemas()
	for name := range set.local {
		if _, ok := set.components[name]; ok {
			t.Errorf("schemas.json declares %s, which openapi.yaml also declares", name)
		}
	}
}

func TestEveryCommandResultResolves(t *testing.T) {
	for _, c := range Commands() {
		if _, err := OutputSchema(c); err != nil {
			t.Errorf("%s: result %q: %v", c.ID, c.Result, err)
		}
	}
}

func TestEveryCommandBelongsToADeclaredGroupOrStandsAlone(t *testing.T) {
	var names []string
	for _, g := range Groups() {
		names = append(names, g.Name)
	}
	for _, c := range Commands() {
		path := c.Path()
		if len(path) == 2 && !slices.Contains(names, path[0]) {
			t.Errorf("%s: group %q is not declared", c.ID, path[0])
		}
		if len(path) > 2 {
			t.Errorf("%s: a command path has at most two words", c.ID)
		}
	}
}
