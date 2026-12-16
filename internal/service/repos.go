package service

import (
	"context"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

func (s server) ListRepos(ctx context.Context, request api.ListReposRequestObject) (api.ListReposResponseObject, error) {
	limit, err := pageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	var after afterCursor
	if _, err := decodeCursor(request.Params.Cursor, &after); err != nil {
		return nil, err
	}
	all, err := s.rest.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	records, err := s.recordsByName(ctx)
	if err != nil {
		return nil, err
	}
	var candidates []github.Repository
	for _, repo := range all {
		_, enrolled := records[repo.FullName()]
		if repo.FullName() > after.After && (enrolled || !isSet(request.Params.Enrolled)) {
			candidates = append(candidates, repo)
		}
	}
	page := candidates[:min(limit, len(candidates))]
	items := make([]api.Repository, 0, len(page))
	for _, repo := range page {
		record, enrolled := records[repo.FullName()]
		view, err := s.repositoryView(ctx, repo, record, enrolled)
		if err != nil {
			return nil, err
		}
		items = append(items, view)
	}
	result := api.ListRepos200JSONResponse{Items: items, HasMore: len(candidates) > limit}
	if result.HasMore {
		result.NextCursor = encodeCursor(afterCursor{After: page[len(page)-1].FullName()})
	}
	return result, nil
}

func (s server) GetRepo(ctx context.Context, request api.GetRepoRequestObject) (api.GetRepoResponseObject, error) {
	full, err := repositoryName(request.Owner, request.Repo)
	if err != nil {
		return nil, err
	}
	owner, name := splitRepository(full)
	repo, err := s.rest.GetRepository(ctx, owner, name)
	if err != nil {
		if failure.Is(err, failure.NotFound) {
			return nil, withRepository(err, full)
		}
		return nil, err
	}
	record, enrolled, err := s.state.Repository(ctx, full)
	if err != nil {
		return nil, err
	}
	view, err := s.repositoryView(ctx, repo, record, enrolled)
	if err != nil {
		return nil, err
	}
	return api.GetRepo200JSONResponse(view), nil
}

func (s *Service) recordsByName(ctx context.Context) (map[string]state.Repository, error) {
	records, err := s.state.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]state.Repository, len(records))
	for _, record := range records {
		byName[record.FullName] = record
	}
	return byName, nil
}

// repositoryView is a repository as the API shows it: its enrollment, and for
// an enrolled one its scale set and job counts.
func (s *Service) repositoryView(ctx context.Context, repo github.Repository, record state.Repository, enrolled bool) (api.Repository, error) {
	files, err := s.rest.Workflows(ctx, repo.Owner, repo.Name, s.config.Pool.Variable)
	if err != nil {
		return api.Repository{}, err
	}
	view := api.Repository{
		Repository: repo.FullName(),
		Owner:      repo.Owner,
		Name:       repo.Name,
		Visibility: api.RepositoryVisibility(repo.Visibility),
		Archived:   repo.Archived,
		Enrollment: api.RepositoryEnrollmentNotEnrolled,
		Workflows:  workflowUsage(files),
	}
	if enrolled {
		counts := s.jobCounts(record.FullName, nil)
		view.Enrollment = api.RepositoryEnrollment(record.Enrollment)
		view.ScaleSetId = new(record.ScaleSetID)
		view.Jobs = &counts
	}
	return view, nil
}

func workflowUsage(files []github.WorkflowFile) api.WorkflowUsage {
	usage := api.WorkflowUsage{Usage: api.None, Files: make([]api.WorkflowFile, 0, len(files))}
	readsVariable, hardcoded := false, false
	for _, file := range files {
		labels := append([]string{}, file.HardcodedLabels...)
		usage.Files = append(usage.Files, api.WorkflowFile{Path: file.Path, ReadsVariable: file.ReadsVariable, HardcodedLabels: labels})
		readsVariable = readsVariable || file.ReadsVariable
		hardcoded = hardcoded || len(labels) > 0
	}
	switch {
	case readsVariable:
		usage.Usage = api.ReadsVariable
	case hardcoded:
		usage.Usage = api.Hardcoded
	}
	return usage
}
