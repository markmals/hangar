package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

// enablePlan is what enabling a repository finds and would change.
type enablePlan struct {
	repository  string
	record      state.Repository
	recorded    bool
	scaleSet    *github.ScaleSet
	sessionOpen bool
	variableSet bool
	readers     []string
	changes     []api.Change
}

func (s server) EnableRepo(ctx context.Context, request api.EnableRepoRequestObject) (api.EnableRepoResponseObject, error) {
	who, err := requireActor(ctx)
	if err != nil {
		return nil, err
	}
	full, err := repositoryName(request.Owner, request.Repo)
	if err != nil {
		return nil, err
	}
	dryRun := isSet(request.Params.DryRun)
	s.enrollment.Lock()
	defer s.enrollment.Unlock()
	plan, err := s.planEnable(ctx, full)
	if err != nil {
		return nil, err
	}
	scaleSetID := plan.scaleSetID()
	if !dryRun {
		if scaleSetID, err = s.applyEnable(ctx, plan, who); err != nil {
			return nil, err
		}
	}
	return api.EnableRepo200JSONResponse(s.enableReceipt(plan, scaleSetID, dryRun, who)), nil
}

// planEnable checks the repository against the enrollment rules and works out
// the changes enabling it needs, reading GitHub and changing nothing.
func (s *Service) planEnable(ctx context.Context, full string) (*enablePlan, error) {
	owner, name := splitRepository(full)
	pool := s.config.Pool
	repo, err := s.rest.GetRepository(ctx, owner, name)
	if err != nil {
		if failure.Is(err, failure.NotFound) {
			return nil, withRepository(err, full)
		}
		return nil, err
	}
	if err := enrollable(repo); err != nil {
		return nil, err
	}
	value, found, err := s.rest.GetVariable(ctx, owner, name, pool.Variable)
	if err != nil {
		return nil, err
	}
	if found && value != pool.Label {
		return nil, failure.New(failure.Conflict, "%s on %s is already %q; hangar never overwrites a value it did not set", pool.Variable, full, value).
			With("repository", full).With("variable", pool.Variable).With("value", value)
	}
	plan := &enablePlan{repository: full, variableSet: found}
	if plan.record, plan.recorded, err = s.state.Repository(ctx, full); err != nil {
		return nil, err
	}
	if plan.scaleSet, err = s.scaleSets.Get(ctx, full, pool.Label); err != nil {
		return nil, err
	}
	if plan.readers, err = s.variableReaders(ctx, owner, name); err != nil {
		return nil, err
	}
	plan.sessionOpen = s.sessions.has(full) && plan.scaleSet != nil && plan.recorded && plan.record.ScaleSetID == plan.scaleSet.ID
	plan.changes = s.enableChanges(plan)
	return plan, nil
}

// enrollable refuses a repository hangar must never serve.
func enrollable(repo github.Repository) error {
	full := repo.FullName()
	switch {
	case !repo.Private():
		return failure.New(failure.PreconditionFailed, "%s is %s; hangar serves private repositories only", full, repo.Visibility).
			With("repository", full).With("reason", "public").With("visibility", repo.Visibility)
	case repo.Archived:
		return failure.New(failure.PreconditionFailed, "%s is archived; its workflows cannot run", full).
			With("repository", full).With("reason", "archived")
	}
	return nil
}

func (s *Service) variableReaders(ctx context.Context, owner, name string) ([]string, error) {
	files, err := s.rest.Workflows(ctx, owner, name, s.config.Pool.Variable)
	if err != nil {
		return nil, err
	}
	var readers []string
	for _, file := range files {
		if file.ReadsVariable {
			readers = append(readers, file.Path)
		}
	}
	return readers, nil
}

func (s *Service) enableChanges(plan *enablePlan) []api.Change {
	pool := s.config.Pool
	changes := []api.Change{}
	switch {
	case plan.scaleSet == nil:
		changes = append(changes, api.Change{Action: api.CreateScaleSet, Detail: fmt.Sprintf("create scale set %q on %s", pool.Label, plan.repository)})
	case !plan.recorded:
		changes = append(changes, api.Change{Action: api.AdoptScaleSet, Detail: fmt.Sprintf("adopt scale set %d (%q) on %s", plan.scaleSet.ID, pool.Label, plan.repository)})
	}
	if !plan.sessionOpen {
		changes = append(changes, api.Change{Action: api.OpenSession, Detail: "open the scale set's message session"})
	}
	if !plan.variableSet {
		detail := fmt.Sprintf("set %s=%s", pool.Variable, pool.Label)
		switch len(plan.readers) {
		case 0:
		case 1:
			detail += "; " + plan.readers[0] + " reads it"
		default:
			detail += "; " + strings.Join(plan.readers, ", ") + " read it"
		}
		changes = append(changes, api.Change{Action: api.SetVariable, Detail: detail})
	}
	return changes
}

func (p *enablePlan) scaleSetID() int {
	if p.scaleSet == nil {
		return 0
	}
	return p.scaleSet.ID
}

// adopted reports whether enabling takes over a scale set hangar has no
// record of; only hangar creates them, so the repository counts as enabled.
func (p *enablePlan) adopted() bool { return p.scaleSet != nil && !p.recorded }

func (p *enablePlan) outcome() api.EnableReceiptOutcome {
	alreadyEnabled := len(p.changes) == 0 && p.record.Enrollment == state.Enabled
	if p.adopted() || alreadyEnabled {
		return api.EnableReceiptOutcomeAlreadyEnabled
	}
	return api.EnableReceiptOutcomeEnabled
}

// applyEnable makes the plan's changes in order, recording each, then records
// the repository as enabled. It returns the scale set's ID.
func (s *Service) applyEnable(ctx context.Context, plan *enablePlan, who actor.Actor) (int, error) {
	enabledAt := s.now()
	if plan.record.Enrollment == state.Enabled {
		if len(plan.changes) == 0 {
			return plan.scaleSetID(), nil
		}
		enabledAt = plan.record.EnabledAt
	}
	owner, name := splitRepository(plan.repository)
	pool := s.config.Pool
	scaleSetID := plan.scaleSetID()
	for _, change := range plan.changes {
		var err error
		switch change.Action {
		case api.CreateScaleSet:
			var created github.ScaleSet
			created, err = s.scaleSets.Create(ctx, plan.repository, pool.Label)
			scaleSetID = created.ID
		case api.OpenSession:
			err = s.openSession(ctx, plan.repository, scaleSetID)
		case api.SetVariable:
			err = s.rest.SetVariable(ctx, owner, name, pool.Variable, pool.Label)
		}
		if err != nil {
			return scaleSetID, err
		}
		if err := s.recordChange(ctx, who, plan.repository, change); err != nil {
			return scaleSetID, err
		}
	}
	return scaleSetID, s.state.PutRepository(ctx, state.Repository{
		FullName: plan.repository, ScaleSetID: scaleSetID, Enrollment: state.Enabled, EnabledAt: enabledAt, Actor: who,
	})
}

// openSession opens the scale set's session now, so enabling fails when it
// cannot, and hands it to a new session loop.
func (s *Service) openSession(ctx context.Context, repository string, scaleSetID int) error {
	previous := s.stopSession(repository)
	session, err := s.scaleSets.OpenSession(ctx, repository, scaleSetID, s.owner)
	if err != nil {
		s.abandon(previous)
		return err
	}
	return s.startSession(state.Repository{FullName: repository, ScaleSetID: scaleSetID}, session, previous)
}

func (s *Service) enableReceipt(plan *enablePlan, scaleSetID int, dryRun bool, who actor.Actor) api.EnableReceipt {
	pool := s.config.Pool
	var id *int
	if scaleSetID != 0 {
		id = new(scaleSetID)
	}
	caveats := []string{}
	if len(plan.readers) == 0 {
		caveats = append(caveats, fmt.Sprintf("no workflow reads %s yet; repos list shows which files name ubuntu-latest", pool.Variable))
	}
	return api.EnableReceipt{
		Target:   plan.repository,
		DryRun:   dryRun,
		Outcome:  plan.outcome(),
		ScaleSet: api.ScaleSetRef{Id: id, Name: pool.Label},
		Variable: api.VariableRef{Name: pool.Variable, Value: new(pool.Label)},
		Changes:  plan.changes,
		Caveats:  caveats,
		Actor:    apiActor(who),
	}
}
