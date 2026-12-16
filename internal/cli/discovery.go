package cli

import (
	"context"
	"strings"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/registry"
)

func cliSearch(_ context.Context, _ *app, in registry.Invocation) (any, error) {
	return registry.Search(in.Arg("intent"), in.Int("limit")), nil
}

// schema prints the contract of the command its words, or its ID, name.
func schema(_ context.Context, _ *app, in registry.Invocation) (any, error) {
	words := strings.Fields(in.Arg("command"))
	name := strings.Join(words, " ")
	for _, c := range registry.Commands() {
		if c.Name() == name || c.ID == name {
			return registry.Describe(c)
		}
	}
	return nil, failure.New(failure.NotFound, "no command %q", name).
		With("command", name).
		Suggest(registry.Suggest(words)...)
}
