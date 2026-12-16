package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

// testingT is what the harness needs from *testing.T and *rapid.T.
type testingT interface {
	Helper()
	Fatalf(format string, args ...any)
	Errorf(format string, args ...any)
	Logf(format string, args ...any)
	Cleanup(func())
}

var (
	t0      = time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	orion   = actor.Actor{Type: actor.UnixUser, Name: "orion"}
	markMac = actor.Actor{Type: actor.SSHKey, Name: "mark-mac"}
)

type harness struct {
	t       testingT
	gh      *fakeGitHub
	engine  *fakeEngine
	images  *fakeImages
	clock   *manualClock
	log     *eventLog
	store   *state.Store
	svc     *Service
	handler http.Handler
	cancel  context.CancelFunc
	done    chan error
}

func testConfig() config.Config {
	return config.Config{
		GitHub:  config.GitHub{AppClientID: "Iv1.test", InstallationID: 1, Owner: "markmals"},
		Service: config.Service{StopGrace: 50 * time.Millisecond},
		SSH:     config.SSH{Listen: ":2222"},
		Pool: config.Pool{
			Label: "tangerine", Variable: "LINUX_RUNNER", Engine: "docker", Slots: 2,
			MemoryBytes: 6 << 30, CPUs: 10, Processes: 4096, JobTimeout: 6 * time.Hour,
			Image: "hangar-runner", Network: "hangar-runners",
		},
	}
}

// newHarness builds a service over fakes, not yet running: three private
// repositories whose ci.yml reads the variable, one public, one archived, and
// a current runner image.
func newHarness(t testingT, dir string, configure ...func(*config.Config)) *harness {
	t.Helper()
	cfg := testConfig()
	for _, change := range configure {
		change(&cfg)
	}
	log := &eventLog{}
	gh := newFakeGitHub(log)
	for _, name := range []string{"ref", "trove", "boxie"} {
		gh.addRepo("markmals", name, "private", false)
		gh.workflows["markmals/"+name] = []github.WorkflowFile{{Path: ".github/workflows/ci.yml", ReadsVariable: true}}
		gh.names["markmals/"+name+":.github/workflows/ci.yml"] = "CI"
	}
	gh.addRepo("markmals", "site", "public", false)
	gh.addRepo("markmals", "old", "private", true)
	current := image("2.330.0")

	store, err := state.Open(filepath.Join(dir, "hangar.sqlite3"))
	if err != nil {
		t.Fatalf("state.Open: %v", err)
	}
	h := &harness{
		t:      t,
		gh:     gh,
		engine: newFakeEngine(cfg.Pool.Slots, log),
		images: &fakeImages{current: &current},
		clock:  &manualClock{now: t0},
		log:    log,
		store:  store,
	}
	svc, err := New(Deps{
		Config:    cfg,
		REST:      gh,
		ScaleSets: gh,
		Engine:    h.engine,
		Images:    h.images,
		Checker:   fakeChecker{},
		State:     store,
		SSH:       api.SSHInfo{Address: ":2222", HostKeyType: "ssh-ed25519", HostKeyFingerprint: "SHA256:host"},
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:       h.clock.Now,
		Owner:     "tangerine",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.svc = svc
	h.handler = svc.Handler()
	t.Cleanup(func() {
		h.stop()
		store.Close()
	})
	return h
}

// start runs the service and waits for its startup to finish.
func (h *harness) start() {
	h.t.Helper()
	h.run()
	h.waitStarted()
}

// run runs the service without waiting for its startup.
func (h *harness) run() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- h.svc.Run(ctx) }()
}

func (h *harness) waitStarted() {
	h.t.Helper()
	select {
	case <-h.svc.started:
	case err := <-h.done:
		h.t.Fatalf("Run ended during startup: %v", err)
	case <-time.After(5 * time.Second):
		h.t.Fatalf("startup did not finish")
	}
}

// stop ends Run and waits for its graceful shutdown.
func (h *harness) stop() error {
	if h.cancel == nil {
		return nil
	}
	h.cancel()
	h.cancel = nil
	select {
	case err := <-h.done:
		return err
	case <-time.After(10 * time.Second):
		h.t.Fatalf("Run did not return after its context ended")
		return nil
	}
}

// do sends one API request as who and decodes the response into out.
func (h *harness) do(method, target string, who *actor.Actor, body any, out any) int {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("encode body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, "http://hangar"+target, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if who != nil {
		request = request.WithContext(actor.With(request.Context(), *who))
	}
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	if out != nil {
		if err := json.Unmarshal(recorder.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: decode %q: %v", method, target, recorder.Body.String(), err)
		}
	}
	return recorder.Code
}

// ok sends a request that must succeed.
func (h *harness) ok(method, target string, who actor.Actor, body any, out any) {
	h.t.Helper()
	var raw json.RawMessage
	if status := h.do(method, target, &who, body, &raw); status != http.StatusOK {
		h.t.Fatalf("%s %s = %d %s", method, target, status, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("decode %s: %v", raw, err)
		}
	}
}

// fail sends a request that must fail with the code and returns its error.
func (h *harness) fail(method, target string, who actor.Actor, body any, code api.ErrorCode, status int) api.Error {
	h.t.Helper()
	var envelope api.ErrorEnvelope
	if got := h.do(method, target, &who, body, &envelope); got != status || envelope.Error.Code != code {
		h.t.Fatalf("%s %s = %d %+v, want %d %s", method, target, got, envelope, status, code)
	}
	return envelope.Error
}

func (h *harness) enable(repository string, who actor.Actor) api.EnableReceipt {
	h.t.Helper()
	var receipt api.EnableReceipt
	h.ok(http.MethodPost, "/v1/repos/"+repository+"/enable", who, nil, &receipt)
	return receipt
}

func (h *harness) disable(repository string, who actor.Actor) api.DisableReceipt {
	h.t.Helper()
	var receipt api.DisableReceipt
	h.ok(http.MethodPost, "/v1/repos/"+repository+"/disable", who, nil, &receipt)
	return receipt
}

func (h *harness) status() api.ServiceStatus {
	h.t.Helper()
	var status api.ServiceStatus
	h.ok(http.MethodGet, "/v1/service/status", orion, nil, &status)
	return status
}

// eventually fails the test unless condition holds within a few seconds.
func (h *harness) eventually(what string, condition func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// deliver posts a message to the repository's session and waits until the
// service acknowledges it.
func (h *harness) deliver(repository string, message *scaleset.RunnerScaleSetMessage) {
	h.t.Helper()
	id := h.gh.post(repository, message)
	h.eventually("message "+repository+" acknowledged", func() bool { return h.gh.isAcked(id) })
}

// waitPolling waits until the repository's session polls with capacity.
func (h *harness) waitPolling(repository string, capacity int) {
	h.t.Helper()
	h.eventually(repository+" polls with capacity", func() bool {
		polls := h.gh.pollsOf(repository)
		return len(polls) > 0 && polls[len(polls)-1].Capacity == capacity && !polls[len(polls)-1].Interrupted
	})
}

// slotsSettled waits until the service holds exactly one slot per live runner.
func (h *harness) slotsSettled() {
	h.t.Helper()
	h.eventually("slots match live runners", func() bool {
		used, _ := h.svc.slots.usage()
		return used == h.engine.live()
	})
}

func jobBase(repository string, requestID int64) scaleset.JobMessageBase {
	owner, name, _ := strings.Cut(repository, "/")
	return scaleset.JobMessageBase{
		RunnerRequestID: requestID,
		OwnerName:       owner,
		RepositoryName:  name,
		JobID:           jobIDOf(requestID),
		JobWorkflowRef:  repository + "/.github/workflows/ci.yml@refs/heads/main",
		JobDisplayName:  "Check",
		WorkflowRunID:   2025,
	}
}

// jobIDOf is the job ID of the test job made with the request ID.
func jobIDOf(requestID int64) string { return fmt.Sprintf("job-%d", requestID) }

// withoutRequestIDs strips the runner request IDs from the message's jobs, as
// GitHub sends the messages of a job it assigns without offering it first.
func withoutRequestIDs(message *scaleset.RunnerScaleSetMessage) *scaleset.RunnerScaleSetMessage {
	for _, m := range message.JobAvailableMessages {
		m.RunnerRequestID = 0
	}
	for _, m := range message.JobAssignedMessages {
		m.RunnerRequestID = 0
	}
	for _, m := range message.JobStartedMessages {
		m.RunnerRequestID = 0
	}
	for _, m := range message.JobCompletedMessages {
		m.RunnerRequestID = 0
	}
	return message
}

// assignment is GitHub's message that it assigned the jobs to the scale set,
// with its statistics: total jobs assigned, none running.
func assignment(repository string, total int, requestIDs ...int64) *scaleset.RunnerScaleSetMessage {
	message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: total}}
	for _, id := range requestIDs {
		message.JobAssignedMessages = append(message.JobAssignedMessages, &scaleset.JobAssigned{JobMessageBase: jobBase(repository, id)})
	}
	return message
}

// withStats gives the message GitHub's statistics.
func withStats(message *scaleset.RunnerScaleSetMessage, assigned, running int) *scaleset.RunnerScaleSetMessage {
	message.Statistics = &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned, TotalRunningJobs: running}
	return message
}

// statistics is a message that carries only GitHub's statistics.
func statistics(assigned, running int) *scaleset.RunnerScaleSetMessage {
	return withStats(&scaleset.RunnerScaleSetMessage{}, assigned, running)
}

// liveFor lists the repository's live runners in start order.
func (h *harness) liveFor(repository string) []string {
	var names []string
	for _, name := range h.engine.liveNames() {
		if h.engine.spec(name).Labels[engine.LabelRepository] == repository {
			names = append(names, name)
		}
	}
	return names
}

// waitLive waits until the repository has exactly count live runners and
// returns them in start order.
func (h *harness) waitLive(repository string, count int) []string {
	h.t.Helper()
	var names []string
	h.eventually(fmt.Sprintf("%s has %d live runners", repository, count), func() bool {
		names = h.liveFor(repository)
		return len(names) == count
	})
	return names
}

func available(repository string, requestIDs ...int64) *scaleset.RunnerScaleSetMessage {
	message := &scaleset.RunnerScaleSetMessage{}
	for _, id := range requestIDs {
		message.JobAvailableMessages = append(message.JobAvailableMessages, &scaleset.JobAvailable{JobMessageBase: jobBase(repository, id)})
	}
	return message
}

func started(repository string, requestID int64, runner string) *scaleset.RunnerScaleSetMessage {
	return &scaleset.RunnerScaleSetMessage{
		JobStartedMessages: []*scaleset.JobStarted{{RunnerName: runner, JobMessageBase: jobBase(repository, requestID)}},
	}
}

func completed(repository string, requestID int64, runner, result string) *scaleset.RunnerScaleSetMessage {
	return &scaleset.RunnerScaleSetMessage{
		JobCompletedMessages: []*scaleset.JobCompleted{{Result: result, RunnerName: runner, JobMessageBase: jobBase(repository, requestID)}},
	}
}

func (h *harness) jobs() []api.Job {
	h.t.Helper()
	var page api.JobPage
	h.ok(http.MethodGet, "/v1/jobs?limit=100", orion, nil, &page)
	return page.Items
}

func (h *harness) job(repository string, requestID int64) (state.Job, bool) {
	h.t.Helper()
	job, found, err := h.store.Job(context.Background(), repository, jobIDOf(requestID))
	if err != nil {
		h.t.Fatalf("Job: %v", err)
	}
	return job, found
}

func (h *harness) record(repository string) (state.Repository, bool) {
	h.t.Helper()
	record, found, err := h.store.Repository(context.Background(), repository)
	if err != nil {
		h.t.Fatalf("Repository: %v", err)
	}
	return record, found
}

// enrollDirectly records an enrolled repository and its scale set without
// the API, as a previous run of the service left them.
func (h *harness) enrollDirectly(repository string, enrollment state.Enrollment) {
	h.t.Helper()
	set, _ := h.gh.Create(context.Background(), repository, "tangerine")
	h.gh.SetVariable(context.Background(), strings.Split(repository, "/")[0], strings.Split(repository, "/")[1], "LINUX_RUNNER", "tangerine")
	err := h.store.PutRepository(context.Background(), state.Repository{
		FullName: repository, ScaleSetID: set.ID, Enrollment: enrollment, EnabledAt: t0, Actor: orion,
	})
	if err != nil {
		h.t.Fatalf("PutRepository: %v", err)
	}
}

func requireNoViolations(t testingT, e *fakeEngine) {
	t.Helper()
	if violations := e.violationList(); len(violations) > 0 {
		t.Fatalf("slot invariant broken: %v", violations)
	}
}

var _ engine.Engine = (*fakeEngine)(nil)

func newTestHarness(t *testing.T, configure ...func(*config.Config)) *harness {
	t.Helper()
	return newHarness(t, t.TempDir(), configure...)
}
