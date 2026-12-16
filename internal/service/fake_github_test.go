package service

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/github"
)

// call is one recorded call to a fake.
type call struct {
	Method     string
	Repository string
	Detail     string
}

// mutatingGitHubMethods change something at GitHub; a dry run calls none.
var mutatingGitHubMethods = []string{"SetVariable", "DeleteVariable", "Create", "Delete", "OpenSession", "JITConfig", "AcquireJobs", "DeleteMessage", "Close"}

// poll is one recorded GetMessage call.
type poll struct {
	Repository  string
	Capacity    int
	Interrupted bool
}

// fakeGitHub is GitHub's REST API and scale set service in memory. Messages
// the test posts to a repository's queue are delivered to whichever session
// of that repository polls next.
type fakeGitHub struct {
	mu        sync.Mutex
	repos     map[string]github.Repository
	variables map[string]map[string]string
	workflows map[string][]github.WorkflowFile
	names     map[string]string
	latest    string
	scaleSets map[string]github.ScaleSet
	nextID    int
	stats     map[string]scaleset.RunnerScaleSetStatistic
	openErr   map[string]error
	repoErr   map[string]error
	// repoErrOnce fails the repository's next GetRepository only.
	repoErrOnce map[string]error
	deleteErr   map[string]error
	queues      map[string]chan *scaleset.RunnerScaleSetMessage
	open        map[string]int
	calls       []call
	polls       []poll
	acked       map[int]bool
	nextMsgID   int
	// acquire picks which offered request IDs GitHub grants; nil grants all.
	acquire func(repository string, ids []int64) []int64
	// onPoll sees every poll whose context is still live when it starts.
	onPoll func(ctx context.Context, repository string, capacity int)
	// onJIT runs inside every JITConfig call, before it returns.
	onJIT func(repository string)
	log   *eventLog
}

func newFakeGitHub(log *eventLog) *fakeGitHub {
	return &fakeGitHub{
		repos:       map[string]github.Repository{},
		variables:   map[string]map[string]string{},
		workflows:   map[string][]github.WorkflowFile{},
		names:       map[string]string{},
		latest:      "2.330.0",
		scaleSets:   map[string]github.ScaleSet{},
		nextID:      40,
		stats:       map[string]scaleset.RunnerScaleSetStatistic{},
		openErr:     map[string]error{},
		repoErr:     map[string]error{},
		repoErrOnce: map[string]error{},
		deleteErr:   map[string]error{},
		queues:      map[string]chan *scaleset.RunnerScaleSetMessage{},
		open:        map[string]int{},
		acked:       map[int]bool{},
		log:         log,
	}
}

func (g *fakeGitHub) addRepo(owner, name, visibility string, archived bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := github.Repository{Owner: owner, Name: name, Visibility: visibility, Archived: archived, DefaultBranch: "main"}
	g.repos[repo.FullName()] = repo
}

func (g *fakeGitHub) setVisibility(repository, visibility string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := g.repos[repository]
	repo.Visibility = visibility
	g.repos[repository] = repo
}

func (g *fakeGitHub) setStats(repository string, assigned, running int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats[repository] = scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned, TotalRunningJobs: running}
}

func (g *fakeGitHub) record(method, repository, detail string) {
	g.calls = append(g.calls, call{method, repository, detail})
	g.log.add(method + " " + repository)
}

func (g *fakeGitHub) callsOf(method string) []call {
	g.mu.Lock()
	defer g.mu.Unlock()
	var matching []call
	for _, c := range g.calls {
		if c.Method == method {
			matching = append(matching, c)
		}
	}
	return matching
}

func (g *fakeGitHub) count(method string) int { return len(g.callsOf(method)) }

func (g *fakeGitHub) callsOfRepository(method, repository string) []call {
	var matching []call
	for _, c := range g.callsOf(method) {
		if c.Repository == repository {
			matching = append(matching, c)
		}
	}
	return matching
}

func (g *fakeGitHub) mutations() []call {
	g.mu.Lock()
	defer g.mu.Unlock()
	var matching []call
	for _, c := range g.calls {
		if slices.Contains(mutatingGitHubMethods, c.Method) {
			matching = append(matching, c)
		}
	}
	return matching
}

func (g *fakeGitHub) variable(repository string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	value, found := g.variables[repository]["LINUX_RUNNER"]
	return value, found
}

func (g *fakeGitHub) scaleSet(repository string) (github.ScaleSet, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	set, found := g.scaleSets[repository]
	return set, found
}

func (g *fakeGitHub) queue(repository string) chan *scaleset.RunnerScaleSetMessage {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.queueLocked(repository)
}

func (g *fakeGitHub) queueLocked(repository string) chan *scaleset.RunnerScaleSetMessage {
	q, found := g.queues[repository]
	if !found {
		q = make(chan *scaleset.RunnerScaleSetMessage, 100)
		g.queues[repository] = q
	}
	return q
}

// post queues a message for the repository's session and returns its ID.
func (g *fakeGitHub) post(repository string, message *scaleset.RunnerScaleSetMessage) int {
	g.mu.Lock()
	g.nextMsgID++
	message.MessageID = g.nextMsgID
	q := g.queueLocked(repository)
	g.mu.Unlock()
	q <- message
	return message.MessageID
}

// redeliver queues a message again with its original ID.
func (g *fakeGitHub) redeliver(repository string, message *scaleset.RunnerScaleSetMessage) {
	g.queue(repository) <- message
}

func (g *fakeGitHub) isAcked(id int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.acked[id]
}

func (g *fakeGitHub) pollsOf(repository string) []poll {
	g.mu.Lock()
	defer g.mu.Unlock()
	var matching []poll
	for _, p := range g.polls {
		if p.Repository == repository {
			matching = append(matching, p)
		}
	}
	return matching
}

func (g *fakeGitHub) openSessions(repository string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open[repository]
}

func notFound(repository string) error {
	return failure.New(failure.NotFound, "GitHub has no repository %s the App can see", repository)
}

// REST

func (g *fakeGitHub) ListRepositories(ctx context.Context) ([]github.Repository, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repos := make([]github.Repository, 0, len(g.repos))
	for _, repo := range g.repos {
		repos = append(repos, repo)
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].FullName() < repos[j].FullName() })
	return repos, nil
}

func (g *fakeGitHub) GetRepository(ctx context.Context, owner, name string) (github.Repository, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	full := owner + "/" + name
	g.record("GetRepository", full, "")
	if err := g.repoErr[full]; err != nil {
		return github.Repository{}, err
	}
	if err := g.repoErrOnce[full]; err != nil {
		delete(g.repoErrOnce, full)
		return github.Repository{}, err
	}
	repo, found := g.repos[full]
	if !found {
		return github.Repository{}, notFound(full)
	}
	return repo, nil
}

func (g *fakeGitHub) GetVariable(ctx context.Context, owner, name, variable string) (string, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	value, found := g.variables[owner+"/"+name][variable]
	return value, found, nil
}

func (g *fakeGitHub) SetVariable(ctx context.Context, owner, name, variable, value string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	full := owner + "/" + name
	g.record("SetVariable", full, variable+"="+value)
	if g.variables[full] == nil {
		g.variables[full] = map[string]string{}
	}
	g.variables[full][variable] = value
	return nil
}

func (g *fakeGitHub) DeleteVariable(ctx context.Context, owner, name, variable string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	full := owner + "/" + name
	g.record("DeleteVariable", full, variable)
	delete(g.variables[full], variable)
	return nil
}

func (g *fakeGitHub) Workflows(ctx context.Context, owner, name, variable string) ([]github.WorkflowFile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.workflows[owner+"/"+name], nil
}

// WorkflowName knows the names set in g.names, keyed by "owner/repo:path".
func (g *fakeGitHub) WorkflowName(ctx context.Context, owner, name, path string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("WorkflowName", owner+"/"+name, path)
	workflow, found := g.names[owner+"/"+name+":"+path]
	if !found {
		return "", failure.New(failure.NotFound, "no workflow file %s", path)
	}
	return workflow, nil
}

func (g *fakeGitHub) LatestRunnerVersion(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("LatestRunnerVersion", "", g.latest)
	return g.latest, nil
}

// publishRunner makes version the latest actions/runner release once the
// service's startup check has read the previous one.
func (h *harness) publishRunner(version string) {
	h.t.Helper()
	h.eventually("startup checks the runner release", func() bool { return h.gh.count("LatestRunnerVersion") > 0 })
	h.gh.mu.Lock()
	defer h.gh.mu.Unlock()
	h.gh.latest = version
}

func (g *fakeGitHub) CheckCredential(ctx context.Context) error { return nil }

// ScaleSets

// Get returns the scale set with the statistics setStats last gave it.
func (g *fakeGitHub) Get(ctx context.Context, repository, name string) (*github.ScaleSet, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("Get", repository, name)
	set, found := g.scaleSets[repository]
	if !found || set.Name != name {
		return nil, nil
	}
	stats := g.stats[repository]
	set.Statistics = &stats
	return &set, nil
}

func (g *fakeGitHub) Create(ctx context.Context, repository, name string) (github.ScaleSet, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	set := github.ScaleSet{ID: g.nextID, Name: name}
	g.record("Create", repository, name)
	g.scaleSets[repository] = set
	return set, nil
}

func (g *fakeGitHub) Delete(ctx context.Context, repository string, id int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("Delete", repository, fmt.Sprint(id))
	if err := g.deleteErr[repository]; err != nil {
		return err
	}
	if g.open[repository] > 0 {
		return failure.New(failure.Conflict, "scale set %d still has a session", id)
	}
	delete(g.scaleSets, repository)
	return nil
}

func (g *fakeGitHub) OpenSession(ctx context.Context, repository string, id int, owner string) (github.Session, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("OpenSession", repository, owner)
	if err := g.openErr[repository]; err != nil {
		return nil, err
	}
	if g.open[repository] > 0 {
		return nil, failure.New(failure.Conflict, "another process holds the session of scale set %d", id)
	}
	g.open[repository]++
	stats := g.stats[repository]
	return &fakeSession{github: g, repository: repository, stats: &stats}, nil
}

func (g *fakeGitHub) JITConfig(ctx context.Context, repository string, id int, runnerName string) (string, error) {
	g.mu.Lock()
	g.record("JITConfig", repository, runnerName)
	onJIT := g.onJIT
	g.mu.Unlock()
	if onJIT != nil {
		onJIT(repository)
	}
	return "jit-secret-" + runnerName, nil
}

// dropSession, queued for a repository, ends its session's poll with an error
// as a dropped connection does.
var dropSession = &scaleset.RunnerScaleSetMessage{}

type fakeSession struct {
	github     *fakeGitHub
	repository string
	stats      *scaleset.RunnerScaleSetStatistic
	closed     bool
}

func (s *fakeSession) GetMessage(ctx context.Context, lastMessageID, maxCapacity int) (*scaleset.RunnerScaleSetMessage, error) {
	g := s.github
	g.mu.Lock()
	index := len(g.polls)
	g.polls = append(g.polls, poll{Repository: s.repository, Capacity: maxCapacity})
	q := g.queueLocked(s.repository)
	onPoll := g.onPoll
	g.mu.Unlock()
	if onPoll != nil && ctx.Err() == nil {
		onPoll(ctx, s.repository, maxCapacity)
	}
	select {
	case message := <-q:
		if message == dropSession {
			return nil, failure.New(failure.Unavailable, "the message session dropped")
		}
		return message, nil
	case <-ctx.Done():
		g.mu.Lock()
		g.polls[index].Interrupted = true
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *fakeSession) DeleteMessage(ctx context.Context, messageID int) error {
	g := s.github
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record("DeleteMessage", s.repository, fmt.Sprint(messageID))
	g.acked[messageID] = true
	return nil
}

func (s *fakeSession) AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error) {
	g := s.github
	g.mu.Lock()
	g.record("AcquireJobs", s.repository, fmt.Sprint(requestIDs))
	acquire := g.acquire
	g.mu.Unlock()
	if acquire != nil {
		return acquire(s.repository, requestIDs), nil
	}
	return requestIDs, nil
}

func (s *fakeSession) Statistics() *scaleset.RunnerScaleSetStatistic { return s.stats }

func (s *fakeSession) Close(ctx context.Context) error {
	g := s.github
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	g.record("Close", s.repository, "")
	g.open[s.repository]--
	return nil
}
