package cli

import (
	"context"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
)

type contextResult struct {
	Selected  *string         `json:"selected"`
	Selection hosts.Selection `json:"selection"`
	Hosts     []contextHost   `json:"hosts"`
}

type contextHost struct {
	hostIdentity
	serviceState
	// SSH is the local service's SSH address and host key, which other
	// machines check with `hosts add --fingerprint`.
	SSH *api.SSHInfo `json:"ssh"`
}

// contextShow reports the known hosts, which one a changing command would
// use and why, and whether each answers.
func contextShow(ctx context.Context, a *app, _ registry.Invocation) (any, error) {
	known, err := a.known()
	if err != nil {
		return nil, err
	}
	result := contextResult{Hosts: []contextHost{}}
	selected, selection, err := hosts.Choose(known, "", a.env.Getenv("HANGAR_HOST"))
	result.Selection = selection
	if err == nil {
		result.Selected = &selected.Name
	}
	for i, state := range a.reachAll(ctx, known) {
		host := contextHost{hostIdentity: identity(known[i]), serviceState: state}
		if known[i].Kind == hosts.KindLocal && state.info != nil {
			host.SSH = &state.info.Ssh
		}
		result.Hosts = append(result.Hosts, host)
	}
	return result, nil
}
