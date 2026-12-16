package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/state"
)

// privacyCache keeps when each repository was last confirmed private.
type privacyCache struct {
	mu        sync.Mutex
	confirmed map[string]time.Time
}

// confirmPrivate reports whether the repository is private, from an answer
// at most privacyMaxAge old.
func (s *Service) confirmPrivate(ctx context.Context, repository string) (bool, error) {
	now := s.now()
	s.privacy.mu.Lock()
	at, found := s.privacy.confirmed[repository]
	s.privacy.mu.Unlock()
	if found && now.Sub(at) <= privacyMaxAge {
		return true, nil
	}
	owner, name := splitRepository(repository)
	repo, err := s.rest.GetRepository(ctx, owner, name)
	if err != nil {
		return false, err
	}
	s.privacy.mu.Lock()
	defer s.privacy.mu.Unlock()
	if !repo.Private() {
		delete(s.privacy.confirmed, repository)
		return false, nil
	}
	s.privacy.confirmed[repository] = now
	return true, nil
}

// requirePrivate confirms the repository is still private, as confirmPrivate
// does, and fails with errNotPrivate when it is not.
func (s *Service) requirePrivate(ctx context.Context, repository string) error {
	private, err := s.confirmPrivate(ctx, repository)
	if err != nil {
		return err
	}
	if !private {
		return errNotPrivate
	}
	return nil
}

// disableNonPrivate takes out a repository found no longer private at once:
// its session is already closed; its variable and scale set are deleted
// without waiting for assigned jobs, which get no runner.
func (s *Service) disableNonPrivate(ctx context.Context, repository string) {
	s.enrollment.Lock()
	defer s.enrollment.Unlock()
	s.abandon(s.stopSession(repository))
	record, found, err := s.state.Repository(ctx, repository)
	if err != nil {
		s.recordEvent(state.EventError, repository, fmt.Sprintf("could not disable %s, found public: %v", repository, err))
		return
	}
	if !found {
		return
	}
	s.recordEvent(state.EventPrivacy, repository,
		fmt.Sprintf("%s is no longer private; hangar disabled it and started no runner for its jobs", repository))
	if err := s.takeOutAtOnce(ctx, record); err != nil && ctx.Err() == nil {
		s.recordEvent(state.EventError, repository, fmt.Sprintf("could not finish disabling %s: %v", repository, err))
		s.retryAsDrain(ctx, record)
	}
}

// retryAsDrain leaves a repository whose take-out failed draining, so the
// drain check deletes its scale set; meanwhile every job it is offered
// repeats the privacy check and gets no runner.
func (s *Service) retryAsDrain(ctx context.Context, record state.Repository) {
	record.Enrollment, record.Actor = state.Draining, serviceActor
	if err := s.state.PutRepository(ctx, record); err != nil {
		s.logger.Error("could not mark a public repository draining", "repository", record.FullName, "error", err)
		return
	}
	if err := s.startSession(record, nil, nil); err != nil {
		s.logger.Warn("could not reopen a public repository's session", "repository", record.FullName, "error", err)
	}
}

func (s *Service) takeOutAtOnce(ctx context.Context, record state.Repository) error {
	owner, name := splitRepository(record.FullName)
	pool := s.config.Pool
	value, found, err := s.rest.GetVariable(ctx, owner, name, pool.Variable)
	if err != nil {
		return err
	}
	if found && value == pool.Label {
		if err := s.rest.DeleteVariable(ctx, owner, name, pool.Variable); err != nil {
			return err
		}
		if err := s.recordChange(ctx, serviceActor, record.FullName, deleteVariableChange(pool.Variable)); err != nil {
			return err
		}
	}
	if err := s.scaleSets.Delete(ctx, record.FullName, record.ScaleSetID); err != nil {
		return err
	}
	if err := s.recordChange(ctx, serviceActor, record.FullName, deleteScaleSetChange(record.ScaleSetID)); err != nil {
		return err
	}
	return s.state.DeleteRepository(ctx, record.FullName)
}

func deleteVariableChange(variable string) api.Change {
	return api.Change{Action: api.DeleteVariable, Detail: "delete " + variable}
}

func deleteScaleSetChange(id int) api.Change {
	return api.Change{Action: api.DeleteScaleSet, Detail: fmt.Sprintf("delete scale set %d", id)}
}
