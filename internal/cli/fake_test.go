package cli

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/listen"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
)

// fakeService answers the API the way a host's service would, from canned
// state. Operations a test does not need are left unimplemented and panic.
type fakeService struct {
	api.StrictServerInterface
	label string

	mu        sync.Mutex
	jobs      []api.Job
	cursors   []*string
	states    []api.RepositoryEnrollment // successive GetRepo answers; the last repeats
	reads     int
	disable   api.DisableReceipt
	refusal   *failure.Error
	addedKeys []api.KeyAdd
}

func newFake(label string) *fakeService {
	return &fakeService{label: label, states: []api.RepositoryEnrollment{api.RepositoryEnrollmentEnabled}}
}

var testPool = api.Pool{Label: "tangerine", Variable: "LINUX_RUNNER", Engine: "docker", Slots: 2, Limits: api.Limits{MemoryBytes: 6 << 30, Cpus: 10, Processes: 4096, JobTimeoutSeconds: 21600}}

func (f *fakeService) info() api.ServiceInfo {
	return api.ServiceInfo{Version: "0.1.0-" + f.label, ApiVersion: buildinfo.APIVersion, Pool: testPool,
		Ssh: api.SSHInfo{Address: ":2222", HostKeyType: "ssh-ed25519", HostKeyFingerprint: "SHA256:" + f.label}}
}

func envelope(failed *failure.Error) api.ErrorEnvelope {
	return api.ErrorEnvelope{Error: api.Error{Code: api.ErrorCode(failed.Code), Message: failed.Message, Retryable: failed.Retryable, Details: failed.Details, Suggestions: failed.Suggestions}}
}

func (f *fakeService) GetInfo(context.Context, api.GetInfoRequestObject) (api.GetInfoResponseObject, error) {
	return api.GetInfo200JSONResponse(f.info()), nil
}

// ListJobs pages through the jobs; a cursor is the index of the next job.
func (f *fakeService) ListJobs(_ context.Context, request api.ListJobsRequestObject) (api.ListJobsResponseObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cursors = append(f.cursors, request.Params.Cursor)
	start := 0
	if request.Params.Cursor != nil {
		start, _ = strconv.Atoi(*request.Params.Cursor)
	}
	end := min(len(f.jobs), start+*request.Params.Limit)
	page := api.JobPage{Items: f.jobs[start:end], HasMore: end < len(f.jobs)}
	if page.HasMore {
		page.NextCursor = new(strconv.Itoa(end))
	}
	return api.ListJobs200JSONResponse(page), nil
}

func (f *fakeService) repository(owner, repo string) api.Repository {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.states[min(f.reads, len(f.states)-1)]
	f.reads++
	r := api.Repository{Repository: owner + "/" + repo, Owner: owner, Name: repo, Visibility: api.Private,
		Enrollment: state, Workflows: api.WorkflowUsage{Usage: api.ReadsVariable, Files: []api.WorkflowFile{}}}
	if state != api.RepositoryEnrollmentNotEnrolled {
		r.ScaleSetId, r.Jobs = new(41), &api.JobCounts{Assigned: 1, Running: 1}
	}
	return r
}

func (f *fakeService) GetRepo(_ context.Context, request api.GetRepoRequestObject) (api.GetRepoResponseObject, error) {
	return api.GetRepo200JSONResponse(f.repository(request.Owner, request.Repo)), nil
}

func (f *fakeService) GetServiceStatus(context.Context, api.GetServiceStatusRequestObject) (api.GetServiceStatusResponseObject, error) {
	return api.GetServiceStatus200JSONResponse(api.ServiceStatus{Version: f.info().Version, Pool: testPool,
		Slots: api.Slots{Total: 2}, Sessions: []api.Session{}, Events: []api.Event{}}), nil
}

func (f *fakeService) EnableRepo(_ context.Context, request api.EnableRepoRequestObject) (api.EnableRepoResponseObject, error) {
	if f.refusal != nil {
		return api.EnableRepodefaultJSONResponse{Body: envelope(f.refusal), StatusCode: f.refusal.Code.HTTPStatus()}, nil
	}
	return api.EnableRepo200JSONResponse(api.EnableReceipt{
		Target: request.Owner + "/" + request.Repo, DryRun: *request.Params.DryRun, Outcome: api.EnableReceiptOutcomeEnabled,
		ScaleSet: api.ScaleSetRef{Id: new(41), Name: "tangerine"}, Variable: api.VariableRef{Name: "LINUX_RUNNER", Value: new("tangerine")},
		Changes: []api.Change{}, Caveats: []string{}, Actor: api.Actor{Type: api.SshKey, Name: "mark-mac"},
	}), nil
}

func (f *fakeService) DisableRepo(context.Context, api.DisableRepoRequestObject) (api.DisableRepoResponseObject, error) {
	return api.DisableRepo200JSONResponse(f.disable), nil
}

func (f *fakeService) AddKey(_ context.Context, request api.AddKeyRequestObject) (api.AddKeyResponseObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addedKeys = append(f.addedKeys, *request.Body)
	return api.AddKey200JSONResponse(api.KeyReceipt{
		Target: request.Body.Name, DryRun: *request.Params.DryRun, Outcome: api.Added,
		Key: api.Key{Name: request.Body.Name, Type: "ssh-ed25519", Fingerprint: "SHA256:x", AddedAt: time.Date(2026, 12, 16, 18, 4, 5, 0, time.UTC),
			AddedBy: api.Actor{Type: api.UnixUser, Name: "orion"}},
		Changes: []api.Change{{Action: api.AddKey, Detail: "authorize " + request.Body.Name}}, Actor: api.Actor{Type: api.UnixUser, Name: "orion"},
	}), nil
}

func handlerFor(fake *fakeService) http.Handler {
	return api.HandlerWithOptions(api.NewStrictHandler(fake, nil), api.StdHTTPServerOptions{})
}

// serveLocal serves the fake on this machine's socket, as `local`.
func (e *testEnv) serveLocal(t *testing.T, fake *fakeService) {
	t.Helper()
	// A Unix socket path must stay short, which a test's TempDir is not on macOS.
	dir, err := os.MkdirTemp("", "hangar-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "hangar.sock")
	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- listen.Serve(ctx, listener, handlerFor(fake)) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	e.vars["HANGAR_SOCKET"] = path
}

// identity is this machine's SSH key, which every test server authorizes.
func (e *testEnv) identity(t *testing.T) sshservertest.Identity {
	t.Helper()
	sshservertest.RequireSSH(t)
	if e.id == nil {
		id := sshservertest.NewIdentity(t, "mark-mac")
		e.id = &id
		e.ssh = sshservertest.Command(t, id)
	}
	return *e.id
}

// serveSSH serves the fake through the service's SSH server and records it
// as a host.
func (e *testEnv) serveSSH(t *testing.T, name string, fake *fakeService) *sshservertest.Running {
	t.Helper()
	running := sshservertest.Start(t, sshservertest.NewKeys(e.identity(t)), handlerFor(fake))
	e.record(t, hosts.Host{Name: name, Kind: hosts.KindSSH, Address: running.Address, Port: running.Port, HostKey: running.HostKey()})
	return running
}

// recordDown records a host whose port refuses every connection.
func (e *testEnv) recordDown(t *testing.T, name string) {
	t.Helper()
	id := e.identity(t)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	e.record(t, hosts.Host{Name: name, Kind: hosts.KindSSH, Address: "127.0.0.1", Port: port, HostKey: id.AuthorizedKey()})
}

func (e *testEnv) record(t *testing.T, h hosts.Host) {
	t.Helper()
	if err := (hosts.Store{Dir: e.configDir}).Put(h); err != nil {
		t.Fatal(err)
	}
}
