package cli

import (
	"context"
	"sync"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
)

// reachTimeout bounds how long `context show` and `hosts list` wait for a
// host that does not answer.
const reachTimeout = 10 * time.Second

// hostIdentity is how a host is reached.
type hostIdentity struct {
	Name    string     `json:"name"`
	Kind    hosts.Kind `json:"kind"`
	Address *string    `json:"address"`
	Port    *int       `json:"port"`
	Socket  *string    `json:"socket"`
}

func identity(h hosts.Host) hostIdentity {
	id := hostIdentity{Name: h.Name, Kind: h.Kind}
	if h.Kind == hosts.KindLocal {
		id.Socket = &h.Socket
	} else {
		id.Address, id.Port = &h.Address, &h.Port
	}
	return id
}

// serviceState is whether a host's service answers, and what it reports.
type serviceState struct {
	Reachable  bool           `json:"reachable"`
	Error      *failure.Error `json:"error"`
	Version    *string        `json:"version"`
	APIVersion *int           `json:"apiVersion"`
	Pool       *api.Pool      `json:"pool"`
	info       *api.ServiceInfo
}

// reachAll asks every host for its service's info at once.
func (a *app) reachAll(ctx context.Context, known []hosts.Host) []serviceState {
	states := make([]serviceState, len(known))
	var wg sync.WaitGroup
	for i, h := range known {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, reachTimeout)
			defer cancel()
			_, info, err := a.connect(ctx, h)
			if err != nil {
				states[i].Error = failure.As(err)
				return
			}
			states[i] = serviceState{Reachable: true, Version: &info.Version, APIVersion: &info.ApiVersion, Pool: &info.Pool, info: &info}
		})
	}
	wg.Wait()
	return states
}
