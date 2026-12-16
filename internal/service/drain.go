package service

import (
	"context"
	"fmt"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/state"
)

type drainOutcome struct {
	finished bool
	counts   api.JobCounts
}

// finishDrain deletes a draining repository's scale set if nothing is
// assigned to it any more, recording the deletion as who's. Its live runners
// and pending offers are assigned jobs, so while it has any the drain cannot
// finish. Otherwise, as idle polls carry no statistics, it reopens the
// session to read fresh ones; a repository that still has work keeps the
// reopened session in a loop that takes over the old loop's offers. The
// caller holds s.enrollment.
func (s *Service) finishDrain(ctx context.Context, record state.Repository, who actor.Actor) (drainOutcome, error) {
	repository := record.FullName
	if live, _ := s.runners.countFor(repository); live > 0 || s.sessions.hasPendingOffers(repository) {
		return drainOutcome{counts: s.jobCounts(repository, nil)}, nil
	}
	cached := s.jobCounts(repository, nil)
	previous := s.stopSession(repository)
	session, err := s.scaleSets.OpenSession(ctx, repository, record.ScaleSetID, s.owner)
	if err != nil {
		s.logger.Warn("could not reopen a draining repository's session", "repository", repository, "error", err)
		return drainOutcome{counts: cached}, s.startSession(record, nil, previous)
	}
	stats := session.Statistics()
	if live, _ := s.runners.countFor(repository); live > 0 || !nothingAssigned(stats) {
		return drainOutcome{counts: s.jobCounts(repository, stats)}, s.startSession(record, session, previous)
	}
	s.closeSession(ctx, repository, session)
	if err := s.scaleSets.Delete(ctx, repository, record.ScaleSetID); err != nil {
		if restartErr := s.startSession(record, nil, previous); restartErr != nil {
			return drainOutcome{counts: cached}, restartErr
		}
		return drainOutcome{counts: cached}, err
	}
	if err := s.recordChange(ctx, who, repository, deleteScaleSetChange(record.ScaleSetID)); err != nil {
		return drainOutcome{}, err
	}
	return drainOutcome{finished: true}, s.state.DeleteRepository(ctx, repository)
}

func nothingAssigned(stats *scaleset.RunnerScaleSetStatistic) bool {
	return stats != nil && stats.TotalAssignedJobs == 0
}

// checkDrains tries to finish every drain, as the disabling actor.
func (s *Service) checkDrains(ctx context.Context) {
	s.enrollment.Lock()
	defer s.enrollment.Unlock()
	records, err := s.state.Repositories(ctx)
	if err != nil {
		s.logger.Error("could not read enrolled repositories", "error", err)
		return
	}
	for _, record := range records {
		if record.Enrollment != state.Draining {
			continue
		}
		if _, err := s.finishDrain(ctx, record, record.Actor); err != nil && ctx.Err() == nil {
			s.recordEvent(state.EventError, record.FullName, fmt.Sprintf("could not finish draining %s: %v", record.FullName, err))
		}
	}
}

// jobCounts are the repository's assigned and running jobs: GitHub's latest
// statistics (stats, or the session's cached ones when nil), and never fewer
// than the runners hangar has live for it.
func (s *Service) jobCounts(repository string, stats *scaleset.RunnerScaleSetStatistic) api.JobCounts {
	if stats == nil {
		stats = s.sessions.stats(repository)
	}
	live, busy := s.runners.countFor(repository)
	counts := api.JobCounts{Assigned: live, Running: busy}
	if stats != nil {
		counts.Assigned = max(counts.Assigned, stats.TotalAssignedJobs)
		counts.Running = max(counts.Running, stats.TotalRunningJobs)
	}
	return counts
}
