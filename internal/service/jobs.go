package service

import (
	"context"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/state"
)

// jobCursor is a state.JobCursor as a page's nextCursor carries it.
type jobCursor struct {
	Finished bool      `json:"finished"`
	At       time.Time `json:"at"`
	ID       int64     `json:"id"`
}

func (s server) ListJobs(ctx context.Context, request api.ListJobsRequestObject) (api.ListJobsResponseObject, error) {
	limit, err := pageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	var position jobCursor
	found, err := decodeCursor(request.Params.Cursor, &position)
	if err != nil {
		return nil, err
	}
	var after *state.JobCursor
	if found {
		after = &state.JobCursor{Finished: position.Finished, At: position.At, ID: position.ID}
	}
	jobs, err := s.state.ListJobs(ctx, after, limit+1)
	if err != nil {
		return nil, err
	}
	page := jobs[:min(limit, len(jobs))]
	result := api.ListJobs200JSONResponse{Items: make([]api.Job, 0, len(page)), HasMore: len(jobs) > limit}
	now := s.now()
	for _, job := range page {
		result.Items = append(result.Items, jobView(job, now))
	}
	if result.HasMore {
		last := page[len(page)-1].Cursor()
		result.NextCursor = encodeCursor(jobCursor{Finished: last.Finished, At: last.At, ID: last.ID})
	}
	return result, nil
}

func jobView(job state.Job, now time.Time) api.Job {
	view := api.Job{
		Id:          job.ID,
		Repository:  job.Repository,
		Workflow:    job.Workflow,
		WorkflowRef: job.WorkflowRef,
		Job:         job.Name,
		RunId:       nonZero(job.RunID),
		Runner:      nonEmpty(job.Runner),
		Container:   nonEmpty(job.Container),
		State:       api.JobState(job.State),
		Result:      nonEmpty(job.Result),
		AcquiredAt:  job.AcquiredAt,
		StartedAt:   nonZeroTime(job.StartedAt),
		FinishedAt:  nonZeroTime(job.FinishedAt),
	}
	if !job.StartedAt.IsZero() {
		end := now
		if !job.FinishedAt.IsZero() {
			end = job.FinishedAt
		}
		view.DurationSeconds = new(int64(end.Sub(job.StartedAt) / time.Second))
	}
	return view
}

func nonEmpty(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func nonZero(number int64) *int64 {
	if number == 0 {
		return nil
	}
	return &number
}

func nonZeroTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
