// Package github is the service's view of GitHub: the REST API through the
// GitHub App's installation, and the runner scale set service. The service
// depends only on these interfaces; tests substitute fakes and the adapters
// in this package talk to GitHub.
//
// Every method that fails because GitHub refused or could not be reached
// returns a *failure.Error: NOT_FOUND for a repository the App cannot see,
// CONFLICT for a scale set session another process holds, UNAVAILABLE for
// network failures, rate limits and 5xx answers.
package github

import (
	"context"

	"github.com/actions/scaleset"
)

// Repository is a repository the App's installation can see.
type Repository struct {
	Owner         string
	Name          string
	ID            int64
	Visibility    string // "private", "public" or "internal"
	Archived      bool
	DefaultBranch string
}

// FullName is owner/name.
func (r Repository) FullName() string { return r.Owner + "/" + r.Name }

// Private reports whether only the owner's collaborators can see the
// repository. Internal repositories exist only in organizations and are not
// private.
func (r Repository) Private() bool { return r.Visibility == "private" }

// WorkflowFile is a workflow file on the default branch that reads the pool's
// variable or names a GitHub-hosted Linux label in runs-on.
type WorkflowFile struct {
	Path            string
	ReadsVariable   bool
	HardcodedLabels []string
}

// REST is the GitHub REST API as the App's installation sees it.
type REST interface {
	// ListRepositories returns every repository the installation can see,
	// sorted by full name.
	ListRepositories(ctx context.Context) ([]Repository, error)
	// GetRepository returns one repository, or NOT_FOUND when the
	// installation cannot see it.
	GetRepository(ctx context.Context, owner, name string) (Repository, error)
	// GetVariable returns a repository Actions variable's value and whether
	// it is set.
	GetVariable(ctx context.Context, owner, name, variable string) (value string, found bool, err error)
	// SetVariable creates the variable or updates its value.
	SetVariable(ctx context.Context, owner, name, variable, value string) error
	// DeleteVariable deletes the variable. Deleting an unset variable is not
	// an error.
	DeleteVariable(ctx context.Context, owner, name, variable string) error
	// Workflows returns the workflow files under .github/workflows on the
	// default branch that read variable (vars.<variable>) or name a
	// GitHub-hosted Linux label (ubuntu-*) in runs-on, sorted by path.
	Workflows(ctx context.Context, owner, name, variable string) ([]WorkflowFile, error)
	// WorkflowName returns the `name:` of the workflow file at path (such as
	// .github/workflows/ci.yml) on the default branch, or the path itself
	// when the file sets no name, as GitHub displays it. It needs only the
	// Contents permission.
	WorkflowName(ctx context.Context, owner, name, path string) (string, error)
	// LatestRunnerVersion returns the version of the latest actions/runner
	// release, without a leading "v".
	LatestRunnerVersion(ctx context.Context) (string, error)
	// CheckCredential proves the App's private key and installation work.
	CheckCredential(ctx context.Context) error
}

// ScaleSet is a runner scale set registered to one repository.
type ScaleSet struct {
	ID   int
	Name string
	// Statistics are GitHub's current counts for the scale set, as of the
	// call that returned it; nil when GitHub sent none. A session's
	// statistics arrive only with messages, so these are the fresh ones.
	Statistics *scaleset.RunnerScaleSetStatistic
}

// ScaleSets manages runner scale sets on repositories, named by full name.
type ScaleSets interface {
	// Get returns the repository's scale set with the name, or nil when none
	// exists.
	Get(ctx context.Context, repository, name string) (*ScaleSet, error)
	// Create registers a scale set whose name is also its only label, in the
	// repository's default runner group, with runner self-update disabled.
	Create(ctx context.Context, repository, name string) (ScaleSet, error)
	// Delete removes the scale set. Deleting a missing scale set is not an
	// error.
	Delete(ctx context.Context, repository string, id int) error
	// OpenSession opens the scale set's message session as owner. It returns
	// CONFLICT when another process holds the session.
	OpenSession(ctx context.Context, repository string, id int, owner string) (Session, error)
	// JITConfig generates a just-in-time configuration for one runner. The
	// result is a credential.
	JITConfig(ctx context.Context, repository string, id int, runnerName string) (string, error)
}

// Session is an open message session on one scale set.
type Session interface {
	// GetMessage long-polls for the next message after lastMessageID,
	// reporting maxCapacity as the most runners the scale set can start. It
	// returns nil when the poll ends with nothing new.
	GetMessage(ctx context.Context, lastMessageID, maxCapacity int) (*scaleset.RunnerScaleSetMessage, error)
	// DeleteMessage acknowledges a message; an unacknowledged message is
	// delivered again.
	DeleteMessage(ctx context.Context, messageID int) error
	// AcquireJobs claims available jobs and returns the request IDs acquired.
	AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error)
	// Statistics are the scale set's statistics when the session opened.
	Statistics() *scaleset.RunnerScaleSetStatistic
	// Close deletes the session. The scale set stays.
	Close(ctx context.Context) error
}
