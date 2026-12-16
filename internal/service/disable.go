package service

import (
	"context"
	"fmt"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/state"
)

func (s server) DisableRepo(ctx context.Context, request api.DisableRepoRequestObject) (api.DisableRepoResponseObject, error) {
	who, err := requireActor(ctx)
	if err != nil {
		return nil, err
	}
	full, err := repositoryName(request.Owner, request.Repo)
	if err != nil {
		return nil, err
	}
	s.enrollment.Lock()
	defer s.enrollment.Unlock()
	receipt, err := s.disable(ctx, full, who, isSet(request.Params.DryRun))
	if err != nil {
		return nil, err
	}
	return api.DisableRepo200JSONResponse(receipt), nil
}

// disable deletes the repository's variable when it holds the pool's label,
// so new runs go back to GitHub's runners, then drains the repository: its
// scale set is deleted once nothing is assigned to it.
func (s *Service) disable(ctx context.Context, full string, who actor.Actor, dryRun bool) (api.DisableReceipt, error) {
	receipt := api.DisableReceipt{
		Target:   full,
		DryRun:   dryRun,
		Outcome:  api.DisableReceiptOutcomeDisabled,
		Variable: api.VariableRef{Name: s.config.Pool.Variable},
		Changes:  []api.Change{},
		Caveats:  []string{},
		Actor:    apiActor(who),
	}
	record, recorded, err := s.state.Repository(ctx, full)
	if err != nil {
		return receipt, err
	}
	visible, err := s.visible(ctx, full, recorded)
	if err != nil {
		return receipt, err
	}
	if visible {
		if err := s.removeVariable(ctx, full, who, dryRun, &receipt); err != nil {
			return receipt, err
		}
	}
	scaleSetID, exists, err := s.scaleSetToRemove(ctx, full, record, recorded, visible)
	if err != nil {
		return receipt, err
	}
	if !exists {
		if recorded && !dryRun {
			return receipt, s.forget(ctx, full)
		}
		return receipt, nil
	}
	if !recorded {
		record = state.Repository{FullName: full, EnabledAt: s.now()}
	}
	record.ScaleSetID, record.Enrollment, record.Actor = scaleSetID, state.Draining, who
	if dryRun {
		return s.predictDrain(ctx, record, receipt)
	}
	if err := s.state.PutRepository(ctx, record); err != nil {
		return receipt, err
	}
	outcome, err := s.finishDrain(ctx, record, who)
	if err != nil {
		return receipt, err
	}
	if outcome.finished {
		receipt.Changes = append(receipt.Changes, deleteScaleSetChange(scaleSetID))
		return receipt, nil
	}
	return draining(receipt, record, outcome.counts, s.config.Pool.Label), nil
}

// forget drops the record of a repository whose scale set is already gone.
func (s *Service) forget(ctx context.Context, full string) error {
	s.abandon(s.stopSession(full))
	return s.state.DeleteRepository(ctx, full)
}

// visible reports whether the App can see the repository. A repository it
// cannot see is NOT_FOUND unless hangar has a record of it to clean up.
func (s *Service) visible(ctx context.Context, full string, recorded bool) (bool, error) {
	owner, name := splitRepository(full)
	_, err := s.rest.GetRepository(ctx, owner, name)
	switch {
	case err == nil:
		return true, nil
	case failure.Is(err, failure.NotFound) && recorded:
		return false, nil
	case failure.Is(err, failure.NotFound):
		return false, withRepository(err, full)
	}
	return false, err
}

// removeVariable deletes the pool's variable when it holds the pool's label
// and leaves a value hangar did not set.
func (s *Service) removeVariable(ctx context.Context, full string, who actor.Actor, dryRun bool, receipt *api.DisableReceipt) error {
	owner, name := splitRepository(full)
	pool := s.config.Pool
	value, found, err := s.rest.GetVariable(ctx, owner, name, pool.Variable)
	switch {
	case err != nil:
		return err
	case !found:
		return nil
	case value != pool.Label:
		receipt.Variable.Value = new(value)
		receipt.Caveats = append(receipt.Caveats, fmt.Sprintf("%s is %q, which hangar did not set; it is left as it is", pool.Variable, value))
		return nil
	}
	change := deleteVariableChange(pool.Variable)
	receipt.Changes = append(receipt.Changes, change)
	if dryRun {
		return nil
	}
	if err := s.rest.DeleteVariable(ctx, owner, name, pool.Variable); err != nil {
		return err
	}
	return s.recordChange(ctx, who, full, change)
}

// scaleSetToRemove finds the repository's scale set: at GitHub when the App
// can see the repository, otherwise from hangar's record.
func (s *Service) scaleSetToRemove(ctx context.Context, full string, record state.Repository, recorded, visible bool) (int, bool, error) {
	if !visible {
		return record.ScaleSetID, recorded, nil
	}
	scaleSet, err := s.scaleSets.Get(ctx, full, s.config.Pool.Label)
	if err != nil || scaleSet == nil {
		return 0, false, err
	}
	return scaleSet.ID, true, nil
}

// predictDrain says whether a real disable would delete the scale set at once,
// deciding as finishDrain does, from the scale set's fresh statistics.
func (s *Service) predictDrain(ctx context.Context, record state.Repository, receipt api.DisableReceipt) (api.DisableReceipt, error) {
	repository := record.FullName
	if live, _ := s.runners.countFor(repository); live > 0 || s.sessions.hasPendingOffers(repository) {
		return draining(receipt, record, s.jobCounts(repository, nil), s.config.Pool.Label), nil
	}
	set, err := s.scaleSets.Get(ctx, repository, s.config.Pool.Label)
	if err != nil {
		return receipt, err
	}
	if set != nil && !nothingAssigned(set.Statistics) {
		return draining(receipt, record, s.jobCounts(repository, set.Statistics), s.config.Pool.Label), nil
	}
	receipt.Changes = append(receipt.Changes, deleteScaleSetChange(record.ScaleSetID))
	return receipt, nil
}

func draining(receipt api.DisableReceipt, record state.Repository, counts api.JobCounts, label string) api.DisableReceipt {
	receipt.Outcome = api.DisableReceiptOutcomeDraining
	receipt.ScaleSet = &api.ScaleSetRef{Id: new(record.ScaleSetID), Name: label}
	receipt.Jobs = &counts
	receipt.Caveats = append(receipt.Caveats, drainCaveat(counts.Assigned))
	return receipt
}

func drainCaveat(assigned int) string {
	switch assigned {
	case 0:
		return "the scale set is deleted once GitHub reports nothing assigned to it"
	case 1:
		return "1 assigned job still runs on the pool; the scale set is deleted when it finishes"
	}
	return fmt.Sprintf("%d assigned jobs still run on the pool; the scale set is deleted when they finish", assigned)
}
