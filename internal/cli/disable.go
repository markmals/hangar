package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
)

const defaultPollInterval = 2 * time.Second

// disabledReceipt is a disable receipt with its host, once the drain is over.
type disabledReceipt struct {
	Host string `json:"host"`
	api.DisableReceipt
}

// reposDisable takes the repository out and, with --wait, reads it back
// until its scale set is gone.
func reposDisable(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	owner, repo := repository(in)
	dryRun := in.Bool("dry-run")
	h, raw, err := a.callChosen(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.DisableRepoWithResponse(ctx, owner, repo, &api.DisableRepoParams{DryRun: &dryRun})
	})
	if err != nil {
		return nil, err
	}
	var receipt api.DisableReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return nil, failure.New(failure.Internal, "%s answered with a malformed receipt: %v", h.Name, err).With("host", h.Name)
	}
	if !in.Bool("wait") || receipt.DryRun || receipt.Outcome == api.DisableReceiptOutcomeDisabled {
		return labeled(raw, h.Name)
	}
	if err := a.waitDisabled(ctx, h, owner, repo, in.Duration("timeout")); err != nil {
		return nil, err
	}
	return drained(h, receipt), nil
}

// drained is the receipt of a drain that finished: the service deleted the
// scale set once its last assigned job ended.
func drained(h hosts.Host, receipt api.DisableReceipt) disabledReceipt {
	if receipt.ScaleSet != nil && receipt.ScaleSet.Id != nil {
		receipt.Changes = append(receipt.Changes, api.Change{
			Action: api.DeleteScaleSet,
			Detail: fmt.Sprintf("delete scale set %d", *receipt.ScaleSet.Id),
		})
	}
	receipt.Outcome = api.DisableReceiptOutcomeDisabled
	receipt.ScaleSet, receipt.Jobs, receipt.Caveats = nil, nil, []string{}
	return disabledReceipt{Host: h.Name, DisableReceipt: receipt}
}

// waitDisabled reads the repository every poll interval until it is not
// enrolled. When the timeout passes first it fails with the last state it
// read; the drain itself continues on the host.
func (a *app) waitDisabled(ctx context.Context, h hosts.Host, owner, repo string, timeout time.Duration) error {
	client, _, err := a.connect(ctx, h)
	if err != nil {
		return err
	}
	read := func() (json.RawMessage, bool, error) {
		r, err := client.GetRepoWithResponse(ctx, owner, repo)
		raw, err := answer(h, r, err)
		if err != nil {
			return nil, false, err
		}
		var state api.Repository
		_ = json.Unmarshal(raw, &state)
		return raw, state.Enrollment == api.RepositoryEnrollmentNotEnrolled, nil
	}
	ticker := time.NewTicker(cmp.Or(a.env.PollInterval, defaultPollInterval))
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var last json.RawMessage
	for {
		select {
		case <-ctx.Done():
			return stillDraining(h, owner+"/"+repo, timeout, last)
		case <-deadline.C:
			if raw, done, err := read(); err == nil {
				if done {
					return nil
				}
				last = raw
			}
			return stillDraining(h, owner+"/"+repo, timeout, last)
		case <-ticker.C:
			raw, done, err := read()
			if err != nil || done {
				return err
			}
			last = raw
		}
	}
}

func stillDraining(h hosts.Host, repository string, timeout time.Duration, last json.RawMessage) error {
	var state any
	_ = json.Unmarshal(last, &state)
	return failure.New(failure.Timeout, "%s is still draining after %s; the drain continues on %s", repository, timeout, h.Name).
		With("host", h.Name).
		With("repository", state).
		Suggest(fmt.Sprintf("hangar repos get %s --host %s", repository, h.Name))
}
