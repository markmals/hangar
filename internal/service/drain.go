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
// finish. Otherwise the scale set's fresh statistics say whether GitHub
// still counts a job assigned: a session's arrive only with messages and can
// stay stale. The caller holds s.enrollment.
func (s *Service) finishDrain(ctx context.Context, record state.Repository, who actor.Actor) (drainOutcome, error) {
	repository := record.FullName
	if live, _ := s.runners.countFor(repository); live > 0 || s.sessions.hasPendingOffers(repository) {
		return drainOutcome{counts: s.jobCounts(repository, nil)}, nil
	}
	set, err := s.scaleSets.Get(ctx, repository, s.config.Pool.Label)
	if err != nil {
		s.logger.Warn("could not read a draining repository's statistics", "repository", repository, "error", err)
		return drainOutcome{counts: s.jobCounts(repository, nil)}, nil
	}
	if set != nil && !nothingAssigned(set.Statistics) {
		return drainOutcome{counts: s.jobCounts(repository, set.Statistics)}, nil
	}
	return s.deleteDrained(ctx, record, who)
}

// deleteDrained closes the drained repository's session, deletes its scale
// set and forgets the repository. A runner its loop started or an offer it
// took before it stopped keeps the drain going, in a loop that takes over the
// offers; so does a failed deletion.
func (s *Service) deleteDrained(ctx context.Context, record state.Repository, who actor.Actor) (drainOutcome, error) {
	repository := record.FullName
	cached := s.jobCounts(repository, nil)
	previous := s.stopSession(repository)
	if live, _ := s.runners.countFor(repository); live > 0 || previous != nil && previous.pending.size() > 0 {
		return drainOutcome{counts: cached}, s.startSession(record, nil, previous)
	}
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
