package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
	"github.com/markmals/hangar/internal/transport"
)

// socket is this machine's service socket: $HANGAR_SOCKET, else the
// platform's.
func (a *app) socket() string {
	return cmp.Or(a.env.Getenv("HANGAR_SOCKET"), config.DefaultSocket)
}

func (a *app) store() (hosts.Store, error) {
	if a.env.ConfigDir == "" {
		return hosts.Store{}, failure.New(failure.PreconditionFailed, "this machine has no home directory to keep ~/.config/hangar in").
			With("reason", "no-home").
			Suggest("Set HOME and run the command again")
	}
	return hosts.Store{Dir: a.env.ConfigDir}, nil
}

func (a *app) known() ([]hosts.Host, error) {
	store, err := a.store()
	if err != nil {
		return nil, err
	}
	return hosts.Known(store, a.socket())
}

func (a *app) ssh() transport.SSH {
	return transport.SSH{Command: a.env.SSH, KnownHostsFile: hosts.Store{Dir: a.env.ConfigDir}.KnownHostsFile()}
}

// chooseHost is the one host a single-host command uses.
func (a *app) chooseHost(in registry.Invocation) (hosts.Host, error) {
	known, err := a.known()
	if err != nil {
		return hosts.Host{}, err
	}
	h, _, err := hosts.Choose(known, in.String("host"), a.env.Getenv("HANGAR_HOST"))
	return h, err
}

func (a *app) connect(ctx context.Context, h hosts.Host) (*api.ClientWithResponses, api.ServiceInfo, error) {
	return transport.Client(ctx, h, a.ssh())
}

// response is what every generated client call returns.
type response interface {
	GetBody() []byte
	StatusCode() int
}

// answer is a call's result body, or the service's failure as ours: its
// envelope passes through unchanged, so its code sets the exit status.
func answer(h hosts.Host, r response, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, transport.CallFailure(h.Name, err)
	}
	if r.StatusCode() != http.StatusOK {
		return nil, transport.ResponseFailure(r.StatusCode(), r.GetBody())
	}
	return r.GetBody(), nil
}

// labeled adds "host" to the front of a JSON object.
func labeled(raw json.RawMessage, host string) (json.RawMessage, error) {
	body := bytes.TrimSpace(raw)
	if len(body) < 2 || body[0] != '{' {
		return nil, failure.New(failure.Internal, "%s answered with something other than a JSON object", host).With("host", host)
	}
	name, _ := json.Marshal(host)
	rest := bytes.TrimSpace(body[1:])
	out := append([]byte(`{"host":`), name...)
	if rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, rest...), nil
}

// call is one API operation on a connected host.
type call func(ctx context.Context, client *api.ClientWithResponses, h hosts.Host) (response, error)

// onHost runs the operation on the chosen host and labels its result.
func (a *app) onHost(ctx context.Context, in registry.Invocation, op call) (any, error) {
	h, raw, err := a.callChosen(ctx, in, op)
	if err != nil {
		return nil, err
	}
	return labeled(raw, h.Name)
}

func (a *app) callChosen(ctx context.Context, in registry.Invocation, op call) (hosts.Host, json.RawMessage, error) {
	h, err := a.chooseHost(in)
	if err != nil {
		return h, nil, err
	}
	raw, err := a.callHost(ctx, h, op)
	return h, raw, err
}

func (a *app) callHost(ctx context.Context, h hosts.Host, op call) (json.RawMessage, error) {
	client, _, err := a.connect(ctx, h)
	if err != nil {
		return nil, err
	}
	r, err := op(ctx, client, h)
	return answer(h, r, err)
}

// hostAnswer is one host's part of a fanout read.
type hostAnswer struct {
	host hosts.Host
	raw  json.RawMessage
	err  *failure.Error
}

// fanout runs the operation on every host at once, answers in host order.
func (a *app) fanout(ctx context.Context, targets []hosts.Host, op call) []hostAnswer {
	answers := make([]hostAnswer, len(targets))
	var wg sync.WaitGroup
	for i, h := range targets {
		wg.Go(func() {
			raw, err := a.callHost(ctx, h, op)
			answers[i] = hostAnswer{host: h, raw: raw}
			if err != nil {
				answers[i].err = failure.As(err)
			}
		})
	}
	wg.Wait()
	return answers
}

type unreachableHost struct {
	Host  string         `json:"host"`
	Error *failure.Error `json:"error"`
}

// noneAnswered fails a fanout read that no host answered: with the one
// host's own failure, or with every host's when there were several.
func noneAnswered(unreachable []unreachableHost) error {
	if len(unreachable) == 1 {
		return unreachable[0].Error
	}
	code := unreachable[0].Error.Code
	for _, u := range unreachable[1:] {
		if u.Error.Code != code {
			code = failure.Unavailable
		}
	}
	return failure.New(code, "no host answered").With("unreachable", unreachable)
}
