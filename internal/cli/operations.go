package cli

import (
	"context"
	"strings"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
	"github.com/markmals/hangar/internal/serve"
)

// repository splits the validated owner/repo argument.
func repository(in registry.Invocation) (owner, repo string) {
	owner, repo, _ = strings.Cut(in.Arg("owner/repo"), "/")
	return owner, repo
}

func reposList(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	enrolled := in.Bool("enrolled")
	return a.readPages(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, limit int, cursor *string) (response, error) {
		return client.ListReposWithResponse(ctx, &api.ListReposParams{Enrolled: &enrolled, Limit: &limit, Cursor: cursor})
	})
}

func reposGet(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	owner, repo := repository(in)
	return a.readObjects(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.GetRepoWithResponse(ctx, owner, repo)
	})
}

func reposEnable(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	owner, repo := repository(in)
	dryRun := in.Bool("dry-run")
	return a.onHost(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.EnableRepoWithResponse(ctx, owner, repo, &api.EnableRepoParams{DryRun: &dryRun})
	})
}

func jobsList(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	return a.readPages(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, limit int, cursor *string) (response, error) {
		return client.ListJobsWithResponse(ctx, &api.ListJobsParams{Limit: &limit, Cursor: cursor})
	})
}

func serviceStatus(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	return a.readObjects(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.GetServiceStatusWithResponse(ctx)
	})
}

// serviceRun serves until the process is told to stop. Its logs go to
// stderr; it prints no result.
func serviceRun(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	return nil, serve.Run(ctx, in.String("config"), a.env.Stderr)
}

func hostCheck(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	return a.onHost(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.CheckHostWithResponse(ctx)
	})
}

func imageGet(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	return a.onHost(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.GetImageWithResponse(ctx)
	})
}

func imageBuild(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	dryRun := in.Bool("dry-run")
	return a.onHost(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.BuildImageWithResponse(ctx, &api.BuildImageParams{DryRun: &dryRun})
	})
}
