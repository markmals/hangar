// Package service is hangar's service: it holds one message session per
// enrolled repository, shares the pool's job slots among them, starts a
// single-job runner for each job GitHub assigns to a repository's scale set,
// and serves the API.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

const (
	housekeepingInterval = 30 * time.Second
	imageRefreshInterval = 24 * time.Hour
	idleRunnerTimeout    = 15 * time.Minute
	privacyMaxAge        = 60 * time.Second
	sessionCloseTimeout  = 10 * time.Second
	eventsShown          = 20
)

// Deps is everything the service is built from.
type Deps struct {
	Config    config.Config
	REST      github.REST
	ScaleSets github.ScaleSets
	Engine    engine.Engine
	Images    engine.Images
	Checker   engine.HostChecker
	State     *state.Store
	// SSH is the SSH server's address and host key, for GET /info.
	SSH    api.SSHInfo
	Logger *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Owner names this service's message sessions; "" means the host name.
	Owner string
}

// Service is the running service.
type Service struct {
	config    config.Config
	rest      github.REST
	scaleSets github.ScaleSets
	engine    engine.Engine
	images    engine.Images
	checker   engine.HostChecker
	state     *state.Store
	ssh       api.SSHInfo
	sshPort   int
	logger    *slog.Logger
	now       func() time.Time
	owner     string

	firstBackoff time.Duration
	maxBackoff   time.Duration

	slots    *slots
	runners  *runners
	sessions *sessions
	privacy  privacyCache
	image    imageHolder
	building sync.Mutex

	// enrollment serializes enrollment changes and session starts: enable,
	// disable, drains, privacy disables and startup. A session loop never
	// takes it, so its holder may stop a loop and wait for it.
	enrollment sync.Mutex
	keys       sync.Mutex

	// base lives until shutdown; session loops and background work derive
	// from it, so loops an API call starts outlive the call.
	base          context.Context
	stopBase      context.CancelFunc
	background    sync.WaitGroup
	drainRequests chan struct{}
	started       chan struct{}
}

// New builds the service. Nothing runs until Run.
func New(deps Deps) (*Service, error) {
	if missing := deps.missing(); missing != "" {
		return nil, fmt.Errorf("service: %s is required", missing)
	}
	sshPort, err := listenPort(deps.Config.SSH.Listen)
	if err != nil {
		return nil, err
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	owner := deps.Owner
	if owner == "" {
		if owner, err = os.Hostname(); err != nil {
			return nil, fmt.Errorf("service: name the session owner: %w", err)
		}
	}
	base, stopBase := context.WithCancel(context.Background())
	return &Service{
		config:        deps.Config,
		rest:          deps.REST,
		scaleSets:     deps.ScaleSets,
		engine:        deps.Engine,
		images:        deps.Images,
		checker:       deps.Checker,
		state:         deps.State,
		ssh:           deps.SSH,
		sshPort:       sshPort,
		logger:        deps.Logger,
		now:           now,
		owner:         owner,
		firstBackoff:  time.Second,
		maxBackoff:    2 * time.Minute,
		slots:         newSlots(deps.Config.Pool.Slots),
		runners:       newRunners(),
		sessions:      newSessions(),
		privacy:       privacyCache{confirmed: map[string]time.Time{}},
		base:          base,
		stopBase:      stopBase,
		drainRequests: make(chan struct{}, 1),
		started:       make(chan struct{}),
	}, nil
}

func (d Deps) missing() string {
	switch {
	case d.REST == nil:
		return "REST"
	case d.ScaleSets == nil:
		return "ScaleSets"
	case d.Engine == nil:
		return "Engine"
	case d.Images == nil:
		return "Images"
	case d.Checker == nil:
		return "Checker"
	case d.State == nil:
		return "State"
	case d.Logger == nil:
		return "Logger"
	}
	return ""
}

func listenPort(address string) (int, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return 0, fmt.Errorf("service: ssh.listen %q: %w", address, err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return 0, fmt.Errorf("service: ssh.listen %q has no port number", address)
	}
	return number, nil
}

// Run starts the service and blocks until ctx ends, then shuts down
// gracefully: it stops acquiring, closes the sessions (scale sets stay), lets
// runners finish for Config.Service.StopGrace and removes the rest.
func (s *Service) Run(ctx context.Context) error {
	exits, stopExits := context.WithCancel(context.Background())
	exitsDone := make(chan struct{})
	go func() {
		defer close(exitsDone)
		s.watchExits(exits)
	}()
	defer func() {
		stopExits()
		<-exitsDone
	}()

	if err := s.startUp(ctx); err != nil {
		s.shutDown()
		return err
	}
	close(s.started)
	<-ctx.Done()
	s.shutDown()
	return nil
}

func (s *Service) startUp(ctx context.Context) error {
	if err := s.removeLeftoverRunners(ctx); err != nil {
		return err
	}
	if _, err := s.state.InterruptUnfinished(ctx, s.now()); err != nil {
		return fmt.Errorf("mark unfinished jobs interrupted: %w", err)
	}
	current, err := s.images.Current(ctx)
	if err != nil {
		return fmt.Errorf("find the runner image: %w", err)
	}
	s.setImage(current)
	if err := s.startSessions(ctx); err != nil {
		return err
	}
	s.goBackground(s.refreshImageDaily)
	s.goBackground(s.housekeep)
	return nil
}

// startSessions starts a session loop for every enrolled repository. The API
// serves while the service starts, so a repository may already have the loop
// enable started for it; it keeps that one.
func (s *Service) startSessions(ctx context.Context) error {
	s.enrollment.Lock()
	defer s.enrollment.Unlock()
	records, err := s.state.Repositories(ctx)
	if err != nil {
		return fmt.Errorf("read enrolled repositories: %w", err)
	}
	for _, record := range records {
		if s.sessions.has(record.FullName) {
			continue
		}
		if err := s.startSession(record, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) shutDown() {
	s.slots.stop()
	s.stopBase()
	for _, loop := range s.sessions.stopAll() {
		s.abandon(loop)
	}
	s.background.Wait()
	if s.runners.waitEmpty(s.config.Service.StopGrace) {
		return
	}
	for _, name := range s.runners.names() {
		s.removeRunner(context.Background(), name, "the service stopped")
	}
}

func (s *Service) goBackground(work func(ctx context.Context)) {
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		work(s.base)
	}()
}

// housekeep removes runners past their limits and finishes drains every
// housekeepingInterval, and finishes drains whenever a runner exits.
func (s *Service) housekeep(ctx context.Context) {
	ticker := time.NewTicker(housekeepingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweepRunners(ctx)
			s.checkDrains(ctx)
		case <-s.drainRequests:
			s.checkDrains(ctx)
		}
	}
}

func (s *Service) requestDrainCheck() {
	select {
	case s.drainRequests <- struct{}{}:
	default:
	}
}
